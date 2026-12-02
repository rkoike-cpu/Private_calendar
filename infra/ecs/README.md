# AWS構築手順(Step 10: ECS)

Step 9でコンテナにしたアプリを、ECS(Fargate)で動かす。テンプレートは2つある。

| テンプレート | スタック名 | 作るもの |
|---|---|---|
| [`ecr.yaml`](./ecr.yaml) | `personal-calendar-ecr` | イメージの置き場(ECRのリポジトリ2つ) |
| [`personal-calendar-ecs.yaml`](./personal-calendar-ecs.yaml) | `personal-calendar-ecs` | ネットワーク・RDS・ALB・CloudFront・ECS・オートスケーリング |

ECSはタスクの起動時にECRからイメージを取得するため、先にECRを作ってイメージをpushし、そのあとで本体のスタックを作る。

すべて東京リージョン(ap-northeast-1)で、AWS CLIで操作する。状態の確認にはコンソールを使う。所要時間の目安は、準備に30分、スタック作成の待ち時間に40〜60分、確認に30分程度。

> **費用に注意**: 本体のスタックを作った時点から課金が始まる(RDSマルチAZ・NAT Gateway 2つ・ALB・Fargateのタスク3つなどで、1時間あたり約$0.25、月$180前後)。提出とメンタリングが終わったら「12. 削除」を行う。

## 0. 前提

- Docker Desktopが動いていること
- AWS CLIで自分のアカウントを操作できること(`aws sts get-caller-identity` でアカウントIDが表示される)。表示されない場合は `aws login` でログインする。初回はリージョンを聞かれるので `ap-northeast-1` と入力し、開いたブラウザでアカウントを選ぶ。アクセスキーは作らず、最長12時間有効な一時的な認証情報だけが手元に残る
- MacがApple Siliconであること。イメージはMacと同じarm64でビルドされ、ECSもarm64(ARM64)で動かす。Intelの機械でビルドする場合は、`docker build` に `--platform linux/arm64` を付ける
- イメージに入るファイル(Goのコードと `frontend/`)の変更が、すべてコミット済みであること。イメージのタグにコミットのハッシュを使うため

## 1. Step 8のスタックが残っていないか確認する

```
aws cloudformation describe-stacks --region ap-northeast-1 --stack-name personal-calendar --query 'Stacks[0].StackStatus'
```

- `Stack with id personal-calendar does not exist` と表示されれば、削除済み。次へ進む
- 状態が表示されれば、残っている。Step 8の手順書の「9. 削除」で削除してから進む(残したままだと、Step 8の分の課金が続く)

本体のテンプレートは、VPCやRDSの論理IDをStep 8とそろえてある。そのため、Step 8のスタックをこのテンプレートで更新して、RDSをデータごと引き継ぐこともできる。この手順書では、新しく作る方法で進める。

## 2. このあとのコマンドで使う値を用意する

ターミナルを開き直したときは、もう一度実行する。リポジトリのフォルダ(`Private_calendar`)で実行する。

```
REGION=ap-northeast-1
REGISTRY=$(aws sts get-caller-identity --query Account --output text).dkr.ecr.$REGION.amazonaws.com
TAG=$(git rev-parse --short HEAD)
PREFIX_LIST_ID=$(aws ec2 describe-managed-prefix-lists --region $REGION \
  --filters Name=prefix-list-name,Values=com.amazonaws.global.cloudfront.origin-facing \
  --query 'PrefixLists[0].PrefixListId' --output text)
echo $TAG $PREFIX_LIST_ID
```

- `TAG`: イメージのタグ。今のコミットのハッシュ(7文字程度)
- `PREFIX_LIST_ID`: CloudFrontのプレフィックスリストID。Step 8では `pl-58a04531` だった

使うAZは、Step 8と同じ `ap-northeast-1a` と `ap-northeast-1c`(テンプレートのデフォルト)。Step 8の確認で、このアカウントではどちらもVPCオリジンが使えないAZ(`apne1-az3`)ではないことがわかっている。

## 3. Parameter Storeの値を確認する

```
aws ssm get-parameters-by-path --region $REGION --path /personal-calendar --query 'Parameters[].Name' --output text
```

名前だけを表示する(値は表示しない)。次の5つが必要である。

| 名前 | 値 |
|---|---|
| `/personal-calendar/DB_PASSWORD` | RDSのパスワード。**英数字のみ・16文字以上** |
| `/personal-calendar/APP_PASSWORD` | ダッシュボードの合言葉。`.env` と同じ値にする(「8. 動作確認」で `.env` から読むため) |
| `/personal-calendar/WEATHER_API_KEY` | WeatherAPI.com のキー |
| `/personal-calendar/VAPID_PUBLIC_KEY` | プッシュ通知の公開鍵 |
| `/personal-calendar/VAPID_PRIVATE_KEY` | プッシュ通知の秘密鍵 |

足りないものは、Systems Managerコンソール >「パラメータストア」>「パラメータの作成」で作る。タイプは**安全な文字列(SecureString)**、KMSキーはデフォルトのまま。値がシェルの履歴に残らないよう、CLIではなくコンソールで入力する。

Step 8で使った `GOOGLE_OAUTH_CREDENTIALS_JSON` は、今回は使わない(Google連携をしないため、テンプレートにダミーの値を書いてある)。

## 4. ECRのスタックを作る

```
aws cloudformation deploy --region $REGION --stack-name personal-calendar-ecr --template-file infra/ecs/ecr.yaml
```

1分ほどで終わる。ECRコンソールに `personal-calendar/backend` と `personal-calendar/frontend` の2つのリポジトリができる。

## 5. イメージをビルドしてpushする

```
aws ecr get-login-password --region $REGION | docker login --username AWS --password-stdin $REGISTRY

docker build -t $REGISTRY/personal-calendar/backend:$TAG .
docker build -t $REGISTRY/personal-calendar/frontend:$TAG ./frontend

docker push $REGISTRY/personal-calendar/backend:$TAG
docker push $REGISTRY/personal-calendar/frontend:$TAG
```

- frontendは、Composeと同じ設定でビルドする(ビルド引数を変えない)。AWSではALBが `/api/*` をGoへ直接送るため、Next.jsの転送の設定は使われない
- リポジトリはタグの上書きを禁止している。同じタグで2回pushするとエラーになる。コードを変えたら、コミットしてから新しいタグでビルドする

ECRコンソールで各リポジトリを開くと、pushしたイメージ(タグ = `TAG` の値)と、脆弱性スキャンの結果が表示される。

## 6. 本体のスタックを作る

```
aws cloudformation deploy --region $REGION \
  --stack-name personal-calendar-ecs \
  --template-file infra/ecs/personal-calendar-ecs.yaml \
  --capabilities CAPABILITY_IAM \
  --parameter-overrides ImageTag=$TAG CloudFrontPrefixListId=$PREFIX_LIST_ID
```

作成には40〜60分かかる。時間がかかるのは主に、RDSのマルチAZ(20〜30分)とCloudFrontのVPCオリジン(最大15分)である。進み具合は、CloudFormationコンソールの「イベント」タブで見られる。

- コマンドは60分で待つのをやめ、`Max attempts exceeded` と表示して終わることがある。その場合も作成は続いているので、コンソールで状態が `CREATE_COMPLETE` になるのを待つ
- `ROLLBACK_COMPLETE` になった場合は、「イベント」タブで最初に `CREATE_FAILED` になった行の「状況の理由」を確認する。スタックを削除してから作り直す

完了したら、出力(URLなど)を表示する。

```
aws cloudformation describe-stacks --region $REGION --stack-name personal-calendar-ecs --query 'Stacks[0].Outputs' --output table
```

## 7. 起動を確認する

- ECSコンソール > クラスター `personal-calendar-ecs` の「サービス」タブで、`frontend` がタスク1つ、`backend` がタスク2つで実行中になっている
- EC2コンソール >「ターゲットグループ」で、`personal-calendar-ecs-frontend` と `personal-calendar-ecs-backend` の「ターゲット」タブを開き、frontendは1つ、backendは2つが `Healthy` になっている

## 8. 動作確認(提出用)

出力の `AppUrl` を、変数 `URL` に入れる。

```
URL=$(aws cloudformation describe-stacks --region $REGION --stack-name personal-calendar-ecs --query "Stacks[0].Outputs[?OutputKey=='AppUrl'].OutputValue" --output text)
echo $URL
```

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

できれば、実際にタスクを1つ止めても応答が続くことを確かめる。次のコマンドで1秒ごとにヘルスチェックを呼びながら、ECSコンソールでサービス `backend` のタスクを1つ選んで「停止」する。

```
while true; do echo "$(date +%T) $(curl -s -o /dev/null -w '%{http_code}' $URL/api/health)"; sleep 1; done
```

`200` が続き、ECSが新しいタスクを起動して2つに戻ることを確認する。止めるときは Ctrl+C。

frontendは1つで動かしているため、同じようにfrontendのタスクを止めると、代わりのタスクが正常になるまで画面が出なくなる。上のコマンドの `$URL/api/health` を `$URL/login` に変えて試すと、`503` などのエラーがしばらく続いたあと、ECSが代わりのタスクを起動して `200` に戻ることを確かめられる。1つにした影響と、ECSが落ちたタスクを自動で入れ替えることの両方を示せる。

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

1. 変更をコミットする
2. 「2.」の値を用意し直し(`TAG` が新しいコミットのハッシュになる)、「5.」でイメージをビルドしてpushする
3. スタックを更新する。指定しなかったパラメータは、前の値のまま使われる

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
  - `CannotPullContainerError`: イメージのタグが違うか、pushする前にスタックを作った。タグが合っている場合は、タスクがNAT Gatewayを通って外に出られていない(タスク用のルートテーブルを確認する)
  - `ResourceInitializationError` で `secrets` を含む: Parameter Storeの値が無いか、名前が違う
  - ログに `exec format error`: イメージのCPUの種類が違う(arm64でビルドし直す)
- **スタックの作成が `Unable to assume the service linked role` で失敗した**: そのアカウントで初めてECSを使うと起きることがある。次を実行してから、スタックを削除して作り直す

  ```
  aws iam create-service-linked-role --aws-service-name ecs.amazonaws.com
  ```

## 12. 削除

```
aws cloudformation delete-stack --region $REGION --stack-name personal-calendar-ecs
aws cloudformation wait stack-delete-complete --region $REGION --stack-name personal-calendar-ecs
aws cloudformation delete-stack --region $REGION --stack-name personal-calendar-ecr
```

- RDSはスナップショットを残さずに、ECRは中のイメージごと削除される
- Parameter Storeの値は、もう使わなければコンソールで削除する
- 動作確認で作った `/tmp/cookie.txt` は、ログイン中のCookieを含むため削除する(`rm /tmp/cookie.txt`)
