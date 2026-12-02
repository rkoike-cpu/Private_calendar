# AWS構築手順(Step 10: ECS)

Step 9でコンテナにしたアプリを、ECS(Fargate)で動かす。テンプレートは2つある。

| テンプレート | スタック名 | 作るもの |
|---|---|---|
| [`ecr.yaml`](./ecr.yaml) | `personal-calendar-ecr` | イメージの置き場(ECRのリポジトリ2つ) |
| [`personal-calendar-ecs.yaml`](./personal-calendar-ecs.yaml) | `personal-calendar-ecs` | ネットワーク・RDS・ALB・CloudFront・ECS・オートスケーリング |

ECSはタスクの起動時にECRからイメージを取得するため、先にECRを作ってイメージをpushし、そのあとで本体のスタックを作る。

すべて東京リージョン(ap-northeast-1)で行う。作業する場所は次の2つで、コマンドの前にどちらで実行するかを書いてある。

| 場所 | 行うこと |
|---|---|
| **CloudShell**(AWSコンソールの中のターミナル) | AWS CLIでの操作(スタックの作成・更新・削除、ECRのログイン用パスワードの取得)。コンソールにログインした権限で、そのままAWS CLIを使える |
| **Mac** | イメージのビルドとpush、curlでの動作確認 |

状態の確認にはコンソールを使う。所要時間の目安は、準備に30分、スタック作成の待ち時間に40〜60分、確認に30分程度。

> **費用に注意**: 本体のスタックを作った時点から課金が始まる(RDSマルチAZ・NAT Gateway 2つ・ALB・Fargateのタスク3つなどで、1時間あたり約$0.25、月$180前後)。提出とメンタリングが終わったら「12. 削除」を行う。

## 0. 前提

- MacでDocker Desktopが動いていること
- AWSコンソールにログインでき、CloudShellを開けること。コンソールのリージョンを東京にし、上部の検索ボックスに「CloudShell」と入力して開く(CloudShell専用の画面が開く)。画面下のツールバーから開いた場合は、「新しいブラウザタブで開く」で専用の画面に切り替える。ツールバーのままだと、「5.」で使う「ファイルのダウンロード」が使えないことがある
- MacがApple Siliconであること。イメージはMacと同じarm64でビルドされ、ECSもarm64(ARM64)で動かす。Intelの機械でビルドする場合は、`docker build` に `--platform linux/arm64` を付ける
- イメージに入るファイル(Goのコードと `frontend/`)の変更が、すべてコミット済みで、GitHubにpush済みであること。イメージのタグにコミットのハッシュを使い、CloudShellはGitHubからコードを取得するため

CloudShellは、キーボードやマウスで20〜30分操作しないとセッションが切れる。コマンドの実行中でも切れる。ホームフォルダのファイルは残るが変数は消えるので、開き直したら「2.」のCloudShellの部分をやり直す。

## 1. Step 8のスタックが残っていないか確認する

**CloudShell**

```
aws cloudformation describe-stacks --region ap-northeast-1 --stack-name personal-calendar --query 'Stacks[0].StackStatus'
```

- `Stack with id personal-calendar does not exist` と表示されれば、削除済み。次へ進む
- 状態が表示されれば、残っている。Step 8の手順書の「9. 削除」で削除してから進む(残したままだと、Step 8の分の課金が続く)

本体のテンプレートは、VPCやRDSの論理IDをStep 8とそろえてある。そのため、Step 8のスタックをこのテンプレートで更新して、RDSをデータごと引き継ぐこともできる。この手順書では、新しく作る方法で進める。

## 2. このあとのコマンドで使う値を用意する

**CloudShell**: 初回だけ、GitHubからコードを取得する。CloudShellのホームフォルダは、セッションが切れても残る。

```
git clone https://github.com/rkoike-cpu/Private_calendar.git
```

2回目以降は、取得済みのコードを最新にする。

```
cd ~/Private_calendar
git pull origin main
```

使う値を用意する。

```
cd ~/Private_calendar
REGION=ap-northeast-1
REGISTRY=$(aws sts get-caller-identity --query Account --output text).dkr.ecr.$REGION.amazonaws.com
TAG=$(git rev-parse --short HEAD)
PREFIX_LIST_ID=$(aws ec2 describe-managed-prefix-lists --region $REGION \
  --filters Name=prefix-list-name,Values=com.amazonaws.global.cloudfront.origin-facing \
  --query 'PrefixLists[0].PrefixListId' --output text)
echo $TAG $PREFIX_LIST_ID
echo REGISTRY=$REGISTRY
```

- `REGISTRY`: ECRの住所。アカウントIDを含む
- `TAG`: イメージのタグ。GitHubにある最新のコミットのハッシュ(7文字程度)
- `PREFIX_LIST_ID`: CloudFrontのプレフィックスリストID。Step 8では `pl-58a04531` だった

**Mac**: リポジトリのフォルダ(`Private_calendar`)で、CloudShellの最後に表示された `REGISTRY=...` の行を貼って実行する。続けて、次を実行する。ターミナルを開き直したときは、どちらももう一度実行する。

```
TAG=$(git rev-parse --short HEAD)
echo $TAG $REGISTRY
```

`TAG` がCloudShellと同じ値であることを確かめる。違う場合は、Macのコミットがpushされていないか、CloudShellのコードが古い。

使うAZは、Step 8と同じ `ap-northeast-1a` と `ap-northeast-1c`(テンプレートのデフォルト)。Step 8の確認で、このアカウントではどちらもVPCオリジンが使えないAZ(`apne1-az3`)ではないことがわかっている。

## 3. Parameter Storeの値を確認する

**CloudShell**

```
aws ssm get-parameters-by-path --region $REGION --path /personal-calendar --query 'Parameters[].Name' --output text
```

名前だけを表示する(値は表示しない)。次の5つが必要である。

| 名前 | 値 |
|---|---|
| `/personal-calendar/DB_PASSWORD` | RDSのパスワード。**英数字のみ・16文字以上** |
| `/personal-calendar/APP_PASSWORD` | ダッシュボードの合言葉。Macの `.env` と同じ値にする(「8. 動作確認」で `.env` から読むため) |
| `/personal-calendar/WEATHER_API_KEY` | WeatherAPI.com のキー |
| `/personal-calendar/VAPID_PUBLIC_KEY` | プッシュ通知の公開鍵 |
| `/personal-calendar/VAPID_PRIVATE_KEY` | プッシュ通知の秘密鍵 |

足りないものは、次の方法で作る。タイプは**安全な文字列(SecureString)**、KMSキーはデフォルトのまま。値をコマンドに直接書くとシェルの履歴に残るため、書かない。

**値の末尾に改行を入れない**。改行が入ると、本体のスタックを作るときにRDSが `Input can't contain control characters` で失敗する。コマンドの出力を `pbcopy` でそのままコピーすると、末尾の改行も一緒にコピーされるので注意する。

- `DB_PASSWORD`: 誰も覚えておく必要がないので、CloudShellで作ってそのまま登録する。値は画面にもシェルの履歴にも出ず、改行も入らない

  ```
  aws ssm put-parameter --region $REGION --name /personal-calendar/DB_PASSWORD --type SecureString --overwrite --value "$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
  ```

- そのほかの4つ: Macの `.env` にある値を使う。Systems Managerコンソール >「パラメータストア」>「パラメータの作成」で作る。値は、Macのリポジトリのフォルダで次を実行してクリップボードに入れ(画面には出ない)、「値」の欄に貼る。`APP_PASSWORD` の部分は、作る名前に変える。改行と空白は、このコマンドで取り除かれる

  ```
  grep '^APP_PASSWORD=' .env | cut -d= -f2- | tr -d '[:space:]' | pbcopy
  ```

Step 8で使った `GOOGLE_OAUTH_CREDENTIALS_JSON` は、今回は使わない(Google連携をしないため、テンプレートにダミーの値を書いてある)。

## 4. ECRのスタックを作る

**CloudShell**

```
aws cloudformation deploy --region $REGION --stack-name personal-calendar-ecr --template-file infra/ecs/ecr.yaml
```

1分ほどで終わる。ECRコンソールに `personal-calendar/backend` と `personal-calendar/frontend` の2つのリポジトリができる。

## 5. イメージをビルドしてpushする

MacではAWS CLIを使わないため、ECRにログインするためのパスワードをCloudShellで取得し、ファイルでMacに渡す。

**CloudShell**: パスワードをファイルに書き出す。

```
aws ecr get-login-password --region $REGION > ~/ecr-password.txt
```

CloudShellの「アクション」>「ファイルのダウンロード」で、パスに `ecr-password.txt` と入力してダウンロードする。終わったら、CloudShellのファイルを消す。

```
rm ~/ecr-password.txt
```

**Mac**: ダウンロードしたファイルでログインし、すぐに消す。ダウンロードフォルダ以外に保存した場合は、パスを変える。

```
docker login --username AWS --password-stdin $REGISTRY < ~/Downloads/ecr-password.txt
rm ~/Downloads/ecr-password.txt
```

`Login Succeeded` と表示されればよい。

- このファイルの中身は、12時間のあいだECRにログインできるパスワードである。チャットやメモに貼らない。ファイル名が `ecr-password.txt` と違う場合は、前回のファイルが残っている。両方消してから、ダウンロードし直す
- ログインは12時間で切れる。そのあとでpushするときは、パスワードの受け渡しからやり直す

**Mac**: イメージをビルドしてpushする。

```
docker build -t $REGISTRY/personal-calendar/backend:$TAG .
docker build -t $REGISTRY/personal-calendar/frontend:$TAG ./frontend

docker push $REGISTRY/personal-calendar/backend:$TAG
docker push $REGISTRY/personal-calendar/frontend:$TAG
```

- frontendは、Composeと同じ設定でビルドする(ビルド引数を変えない)。AWSではALBが `/api/*` をGoへ直接送るため、Next.jsの転送の設定は使われない
- リポジトリはタグの上書きを禁止している。同じタグで2回pushするとエラーになる。コードを変えたら、コミットしてから新しいタグでビルドする

ECRコンソールで各リポジトリを開くと、pushしたイメージ(タグ = `TAG` の値)と、脆弱性スキャンの結果が表示される。

## 6. 本体のスタックを作る

**CloudShell**

```
aws cloudformation deploy --region $REGION \
  --stack-name personal-calendar-ecs \
  --template-file infra/ecs/personal-calendar-ecs.yaml \
  --capabilities CAPABILITY_IAM \
  --parameter-overrides ImageTag=$TAG CloudFrontPrefixListId=$PREFIX_LIST_ID
```

作成には40〜60分かかる。時間がかかるのは主に、RDSのマルチAZ(20〜30分)とCloudFrontのVPCオリジン(最大15分)である。進み具合は、CloudFormationコンソールの「イベント」タブで見られる。

- コマンドが途中で終わっても、作成は続いている。CloudShellのセッションが切れた場合や、60分で待つのをやめて `Max attempts exceeded` と表示された場合は、コンソールで状態が `CREATE_COMPLETE` になるのを待つ
- `ROLLBACK_COMPLETE` になった場合は、作成に失敗している。次のコマンドで、失敗した部品と理由を表示する。新しい順に並ぶので、一番下の行が最初に失敗した部品で、そこに原因がある(それより上の行は、巻き添えで中止された部品であることが多い)

  ```
  aws cloudformation describe-stack-events --region $REGION --stack-name personal-calendar-ecs --query "StackEvents[?ResourceStatus=='CREATE_FAILED'].[LogicalResourceId,ResourceStatusReason]" --output text
  ```

  原因を直したら、スタックを削除してから作り直す(`ROLLBACK_COMPLETE` のスタックは更新できない)。

  ```
  aws cloudformation delete-stack --region $REGION --stack-name personal-calendar-ecs
  aws cloudformation wait stack-delete-complete --region $REGION --stack-name personal-calendar-ecs
  ```

完了したら、出力(URLなど)を表示する。

**CloudShell**

```
aws cloudformation describe-stacks --region $REGION --stack-name personal-calendar-ecs --query 'Stacks[0].Outputs' --output table
```

## 7. 起動を確認する

- ECSコンソール > クラスター `personal-calendar-ecs` の「サービス」タブで、`frontend` がタスク1つ、`backend` がタスク2つで実行中になっている
- EC2コンソール >「ターゲットグループ」で、`personal-calendar-ecs-frontend` と `personal-calendar-ecs-backend` の「ターゲット」タブを開き、frontendは1つ、backendは2つが `Healthy` になっている

## 8. 動作確認(提出用)

**CloudShell**: 出力の `AppUrl` を表示する。

```
echo URL=$(aws cloudformation describe-stacks --region $REGION --stack-name personal-calendar-ecs --query "Stacks[0].Outputs[?OutputKey=='AppUrl'].OutputValue" --output text)
```

**Mac**: 表示された `URL=https://...` の行を貼って実行する。ここから先のcurlは、すべてMacで行う(合言葉を、Macの `.env` から読むため)。

1. 疎通(ALBからGoへ直接届く)

```
curl -i $URL/api/health
```

準備: ログインする。合言葉は `.env` から読み、コマンドにも出力にも出さない。

```
APP_PASSWORD=$(grep '^APP_PASSWORD=' .env | cut -d= -f2- | tr -d '[:space:]')
curl -i -c /tmp/cookie.txt -X POST $URL/api/login --data-urlencode "password=$APP_PASSWORD"
```

2. 書き込み(POST)

```
curl -i -b /tmp/cookie.txt -X POST $URL/api/tasks -H "Content-Type: application/json" -d '{"title":"Step 10 の動作確認","dueDate":"2026-12-01"}'
```

3. 読み取り(GET)

```
curl -i -b /tmp/cookie.txt $URL/api/tasks
```

- 結果をレポートに貼るときは、`set-cookie` に出る `viewer_session` の値を伏せる
- ブラウザでも `AppUrl` を開き、ログイン、ダッシュボード(今日の天気)、ToDoの追加ができることを確認する

## 9. 机上確認(提出用のスクリーンショット)

### 可用性

- ECSコンソールで、サービス `backend` の「タスク」タブ。タスク2つが別々のAZで動いていて、ヘルスステータスが正常
- ターゲットグループ `personal-calendar-ecs-backend` の「ターゲット」タブ(2つとも `Healthy`)と「ヘルスチェック」タブ(パス `/api/health`、間隔10秒、2回連続の失敗で異常)
- サービス `backend` のデプロイの設定。最小実行タスクの割合が100%で、サーキットブレーカー(失敗したら元の版に戻す)が有効

できれば、実際にタスクを1つ止めても応答が続くことを確かめる。Macで次のコマンドを実行して1秒ごとにヘルスチェックを呼びながら、ECSコンソールでサービス `backend` のタスクを1つ選んで「停止」する。

```
while true; do echo "$(date +%T) $(curl -s -o /dev/null -w '%{http_code}' $URL/api/health)"; sleep 1; done
```

`200` が続き、ECSが新しいタスクを起動して2つに戻ることを確認する。止めるときは Ctrl+C。

frontendは1つで動かしているため、同じようにfrontendのタスクを止めると、代わりのタスクが正常になるまで画面を新しく開けなくなる。上のコマンドの `$URL/api/health` を `$URL/login` に変えて試すと、`503` などのエラーがしばらく続いたあと、ECSが代わりのタスクを起動して `200` に戻ることを確かめられる。1つにした影響と、ECSが落ちたタスクを自動で入れ替えることの両方を示せる。

このとき、ブラウザでダッシュボードを開いたままにしておき、止まっている間にToDoを追加してみる。追加できれば、開いている画面はfrontendが止まっても使い続けられる(画面のプログラムはブラウザで動き、APIはALBからbackendへ直接届く)ことを示せる。

### スケーリング

- サービス `backend` の自動スケーリングの設定。最小2・最大6で、スケーリングポリシーが2つ(`...-backend-scale-out` と `...-backend-scale-in`)ある
- CloudWatchコンソール >「アラーム」。`personal-calendar-ecs-backend-cpu-high`(CPU使用率が2分続けて70%超)と `personal-calendar-ecs-backend-cpu-low`(5分続けて30%未満)

負荷がないときは、`cpu-low` のアラームが「アラーム状態」になっている。タスクを減らそうとしても、最小の2から減らないだけなので、異常ではない。

### ネットワーク(任意)

タスクをプライベートサブネットに置き、外への通信をNAT Gatewayに通していることを示す。

- VPCコンソール >「NATゲートウェイ」。`personal-calendar-ecs-nat-1` と `personal-calendar-ecs-nat-2` が、別々のAZのパブリックサブネットにあり、状態が「Available」
- VPCコンソール >「ルートテーブル」。`personal-calendar-ecs-app-1` と `personal-calendar-ecs-app-2` の「ルート」タブで、`0.0.0.0/0` の行がそれぞれ別のNAT Gateway(`nat-...`)を向いている
- ECSコンソールで、タスクの詳細の「ネットワーク」。サブネットが `personal-calendar-ecs-app-...` で、パブリックIPが無い

## 10. コードを更新したとき

1. **Mac**: 変更をコミットし、GitHubにpushする(`git push origin main`)
2. **CloudShell**: 「2.」の「2回目以降」でコードを最新にし、値を用意し直す(`TAG` が新しいコミットのハッシュになる)
3. **Mac**: 「2.」の `TAG` を用意し直し、「5.」でイメージをビルドしてpushする。ログインから12時間たっていれば、パスワードの受け渡しからやり直す
4. **CloudShell**: スタックを更新する。指定しなかったパラメータは、前の値のまま使われる

```
aws cloudformation deploy --region $REGION \
  --stack-name personal-calendar-ecs \
  --template-file infra/ecs/personal-calendar-ecs.yaml \
  --capabilities CAPABILITY_IAM \
  --parameter-overrides ImageTag=$TAG
```

ECSは新しいタスクを起動し、それが正常になってから古いタスクを止める。そのため、止まらずに入れ替わる。

## 11. 困ったとき

- **ログを見る**: CloudWatchコンソール >「ロググループ」> `/personal-calendar/ecs`。ストリームは `backend/backend/<タスクID>` と `frontend/frontend/<タスクID>`
- **タスクが起動しない**: ECSコンソールで、サービスのイベント(デプロイの経過)と、停止したタスクの「停止理由」を見る
  - `CannotPullContainerError`: ECRに、指定したタグのイメージが無い。タグが違うか、pushする前にスタックを作った。ECRコンソールで、pushしたタグを確認する
  - `ResourceInitializationError`: イメージを取得する前の準備(ECRのログイン情報と、Parameter Storeの値の取得)で失敗した。`unable to pull secrets or registry auth` という文は、次のどちらの原因でも出る。メッセージの続きで見分ける
    - `i/o timeout`・`dial tcp`・`context deadline exceeded` などを含む: タスクから外へ出られていない。VPCコンソールの「ルートテーブル」で、`personal-calendar-ecs-app-1` と `personal-calendar-ecs-app-2` の `0.0.0.0/0` がNAT Gatewayを向いているかを確認する
    - それ以外で、Parameter Store(`ssm`)のことが書いてある: 値が無いか、名前が違う。「3.」で確認する
  - ログに `exec format error`: イメージのCPUの種類が違う(arm64でビルドし直す)
- **スタックの作成で、`Database` が `Input can't contain control characters` で失敗した**: `DB_PASSWORD` の値に、改行などの制御文字が入っている。「3.」のコマンドで作り直してから、「6.」の手順でスタックを削除して作り直す
- **スタックの作成が `Unable to assume the service linked role` で失敗した**: そのアカウントで初めてECSを使うと起きることがある。CloudShellで次を実行してから、スタックを削除して作り直す

  ```
  aws iam create-service-linked-role --aws-service-name ecs.amazonaws.com
  ```

## 12. 削除

**CloudShell**

```
aws cloudformation delete-stack --region $REGION --stack-name personal-calendar-ecs
aws cloudformation wait stack-delete-complete --region $REGION --stack-name personal-calendar-ecs
aws cloudformation delete-stack --region $REGION --stack-name personal-calendar-ecr
```

- RDSはスナップショットを残さずに、ECRは中のイメージごと削除される
- 削除を待つコマンドの途中でCloudShellのセッションが切れた場合は、コンソールで `personal-calendar-ecs` が消えたのを確かめる。そのあと「2.」の値を用意し直してから、3行目を実行する
- Parameter Storeの値は、もう使わなければコンソールで削除する
- Macの `/tmp/cookie.txt` は、ログイン中のCookieを含むため削除する(`rm /tmp/cookie.txt`)
