# Step 10 レポート: ECSでアプリを動かす(Personal Calendar)

## はじめに

Step 9でコンテナにした個人用カレンダーアプリを、AWSのECS(Fargate)で動かした。この資料は、Step 10の提出物と、発表の資料を兼ねる。発表では、次の順に話す。

1. **構成図**: 全体の形(draw.ioの図を画面共有で説明する)
2. **設計思想**: 何を大事にして決めたか
3. **課題の要件と確認**: 要件ごとに、どう満たし、どう確かめたか
4. **動作確認の結果**: curlとブラウザでの確認
5. **机上確認**: 設定画面で、基準を満たす設定になっていることを示す
6. **追加のテスト**: タスクを止めたり増やしたりして、仕組みが実際に働くかを確かめた結果
7. **弱いところ**: 分かっている弱点と、本番ならどうするか
8. **まとめ**: 苦労したこと・工夫したこと・学んだこと

詳しい説明は [`ecs-overview.md`](./ecs-overview.md)、構築の手順は [`infra/ecs/README.md`](../infra/ecs/README.md) にある。

## 1. 構成図

![AWS構成図](./images/ecs-architecture.png)

編集用の元データは[`ecs-architecture.drawio`](./ecs-architecture.drawio)(draw.io / app.diagrams.net で開く)。発表では、このdraw.ioの図を画面共有で見せる。

- インターネットからの入口は、CloudFront(HTTPS)だけである。CloudFrontは、VPCオリジンを使い、インターネットを通らずに内部向けALBへつなぐ
- ALBはパスで振り分ける。`/api/*` と `/auth/google/*` はbackend(Go)へ、それ以外の画面はfrontend(Next.js)へ送る
- frontendとbackendは、ECS(Fargate)の別々のサービスで動く。backendはCPU使用率に応じて2〜6個に増減し、frontendは1個で固定する
- タスクはプライベートサブネットに置き、パブリックIPを持たない。外への通信は、AZごとのNAT Gatewayを通る
- すべてを東京リージョンの2つのAZ(1aと1c)に分けて置く。DBは、Step 8と同じ定義のRDS(マルチAZ)である
- イメージはECRに置き、AWSの部品はすべてCloudFormationで作る

| 比べること | Step 8(EC2) | Step 10(ECS) |
|---|---|---|
| アプリの動かし方 | EC2を2台。それぞれの中でNext.jsとGoを両方動かす | ECSのサービス2つ(frontendとbackend) |
| 数の増やし方 | Next.jsとGoを別々には増やせない | backendだけを増減できる |
| 落ちたときの入れ替え | 新しいEC2で、GitHubからコードを取得してビルドし直す(10分前後) | ビルド済みのイメージを起動するだけ(テストでは約30秒で戻った) |
| サーバーを置く場所 | パブリックサブネット | プライベートサブネット + NAT Gateway |

### 採用したサービス

| 層 | サービス | 用途 |
|---|---|---|
| 配信 | CloudFront(VPCオリジン) | HTTPS終端と、内部向けALBへの非公開の接続 |
| 負荷分散 | ALB(内部向け) | パスでfrontendとbackendに振り分け、ヘルスチェックで異常なタスクを切り離す |
| コンテナの実行 | ECS on Fargate(サービス2つ、ARM64) | frontend(Next.js)を1つ、backend(Go)を2〜6つ動かす。落ちたタスクを自動で入れ替える |
| イメージの置き場 | ECR(リポジトリ2つ) | イメージの保管。タグはコミットのハッシュで上書き禁止、pushのたびに脆弱性スキャン |
| 自動スケーリング | Application Auto Scaling(ステップスケーリング) | backendのタスク数を、CPU使用率に応じて2〜6で増減する |
| 監視 | CloudWatch(アラーム2つ、Logs) | CPU使用率でスケーリングを動かす。タスクのログを集める |
| データ | RDS for PostgreSQL(db.t4g.micro・マルチAZ) | 永続化(Step 8と同じ定義) |
| ネットワーク | VPC / サブネット8つ / Internet Gateway / NAT Gateway 2つ | 通信経路の制御。タスクの外への通信は、AZごとのNAT Gatewayを通す |
| 権限 | IAM(タスク実行ロール) | ECRからのイメージの取得、Parameter Storeの値の読み込み、ログの送信 |
| 設定 | Systems Manager パラメータストア | パスワードやAPIキーの保管(SecureString) |
| 構築 | CloudFormation(スタック2つ) | ECRと本体を、テンプレートで作成・削除する |
| 操作 | CloudShell | AWS CLIでの操作(スタックの作成・更新・削除) |

### 今回の範囲から外したもの

Googleカレンダーとの連携は、Step 8と同じく、社内のセキュリティ上の判断により使わない。テンプレートにはダミーの値を入れ、それ以外の機能(合言葉ログイン・ToDo・天気・プッシュ通知の登録)で動作を確認した。

## 2. 設計思想

### APIを止めない

- backendを最低2つ、2つのAZに分けて置く。ALBが10秒ごとに確かめ、2回続けて失敗したタスクを切り離す。ECSが代わりのタスクを起動する
- 更新では、新しいタスクが正常になってから古いタスクを止める。失敗したら、サーキットブレーカーが元の版に戻す
- ヘルスチェックではDBを確かめない。RDSの切り替え中に、すべてのbackendが異常と判定されて入れ替えられるのを防ぐため

### 重いところだけを増やす

- 処理が重いのは、DBや外部APIを使うbackendである。frontendとbackendを別のサービスに分け、backendだけを増減する
- ALBが `/api/*` をbackendへ直接送る。画面のプログラムはブラウザで動き、APIはブラウザから呼ばれるため、frontendは画面を配るだけで済む
- backendは状態を持たない。ログインのセッションはDBにあるので、どのタスクが受けても同じ結果になる

### 入口を1つにして、二重に守る

- インターネットから入れるのはCloudFrontだけである。ALB・タスク・DBはプライベートサブネットに置き、パブリックIPを持たない
- セキュリティグループでも、CloudFront → ALB → タスク → DB の順にだけ通す。経路と許可の二重の守りになる
- 秘密情報(DBのパスワードやAPIキー)はイメージに入れず、Parameter Storeから起動時に渡す
- タスクをプライベートサブネットに置いたのは、以前のメンタリングで「本番ではパブリックサブネットに置かない」とフィードバックを受けたためである

### ECSの良さを見せる

- frontendは、本来は可用性のためにAZごとに1つ(計2つ)置くのが望ましい。それでもあえて1つにして、サービスごとに数を決められることと、落ちたタスクをECSが自動で入れ替えることを示す
- frontendが止まっても、APIと、すでに開いている画面は使い続けられる。困るのは、止まっている間(テストでは約30秒)に画面を開き直す人だけである

### 誰がやっても同じものができる

- AWSの部品はすべてCloudFormationで作り、手順をREADMEにまとめた
- イメージのタグはコミットのハッシュにし、上書きを禁止した。どのコードが動いているかを特定できる

## 3. 課題の要件と確認

| 要件 | どう満たしたか | 確かめ方 | 結果 |
|---|---|---|---|
| バックエンドのイメージをレジストリに置く | ECR(タグはコミットのハッシュ、上書き禁止、pushのたびに脆弱性スキャン) | ECRのイメージ一覧 | タグ `cd22c80` のイメージを確認した。スキャンで重大1件・高10件が見つかった(5章、7章) |
| コンテナで動かし、インターネットから使える | ECS on Fargate。CloudFront経由で公開 | curl(疎通・書き込み・読み取り)とブラウザ | curlはすべて成功した。ブラウザでも、ログイン・天気の表示・ToDoの追加ができた(4章) |
| ALBで振り分け、異常なコンテナを切り離す | ターゲットグループのヘルスチェック(`/api/health`、10秒ごと、2回続けて失敗で異常) | 設定画面と、1aのタスクの通信を止めるテスト | 設定は確認した(5章)。1aのタスクの通信を止めると、ALBがそのタスクを切り離し、APIは約24秒で `200` に戻った。ECSも、ヘルスチェックに失敗したタスクを入れ替えた(6章) |
| 一部のコンテナが壊れても応答が続く | backendを2つのAZに分けて最低2つ置き、ECSが自動で入れ替える | backendのタスクを止めるテスト | 2つのAZで動いていることを確認した(5章)。タスクを1つ止めても `200` が続いた(6章) |
| Step 8のRDSを使う | Step 8のスタックは削除済みのため、Step 8と同じ定義(同じ論理ID)のRDS(マルチAZ)を作り直した。Step 8のスタックが残っていれば、このテンプレートで更新して、データごと引き継げる | RDSの設定画面 | マルチAZで動いていることを確認した(5章) |
| 2〜6個で自動で増減する(CPU 70%超で増やし、30%未満で減らす) | ステップスケーリングと、CloudWatchのアラーム2つ | 設定画面と、スケーリングのテスト | 設定は確認した(5章)。負荷をかけるとCPU使用率が70%を超え、2つから4つまで増えた(6章) |
| frontendも動かす(任意) | 別のサービスで1個に固定(本来は2個が望ましい) | ブラウザ | 画面が表示され、操作できた(4章) |

## 4. 動作確認の結果

`URL` には、CloudFrontのURL(スタックの出力 `AppUrl`)が入っている。

### 疎通(`GET /api/health`)

```
$ curl -i $URL/api/health
HTTP/2 200
(ヘッダーは省略)

{"status":"ok"}
```

### ログイン(`POST /api/login`)

合言葉は `.env` から読み、コマンドにも出力にも出さない。

```
$ curl -i -c /tmp/cookie.txt -X POST $URL/api/login --data-urlencode "password=$APP_PASSWORD"
HTTP/2 302
set-cookie: viewer_session=(伏せる); Path=/; Max-Age=31536000; HttpOnly; SameSite=Lax
location: /
x-cache: Miss from cloudfront
x-amz-cf-pop: NRT12-P6
(ほかのヘッダーは省略)
```

`x-amz-cf-pop: NRT12-P6` は、東京(成田)のCloudFrontを通ったことを示す。`x-cache: Miss from cloudfront` は、CloudFrontがキャッシュせずにALBへ送ったことを示す(キャッシュしない設定のため)。

### 書き込み(`POST /api/tasks`)

```
$ curl -i -b /tmp/cookie.txt -X POST $URL/api/tasks -H "Content-Type: application/json" -d '{"title":"Step 10 の動作確認","dueDate":"2026-12-01"}'
HTTP/2 200
{"ID":"00da1bce9de791089016ed2992e5cdbd","Title":"Step 10 の動作確認","DueDate":"2026-12-01","Done":false}
```

### 読み取り(`GET /api/tasks`)

```
$ curl -i -b /tmp/cookie.txt $URL/api/tasks
HTTP/2 200
[{"ID":"00da1bce9de791089016ed2992e5cdbd","Title":"Step 10 の動作確認","DueDate":"2026-12-01","Done":false}]
```

書き込んだToDoを読み取れたので、backendがRDSに読み書きできている。

### ブラウザ

ログイン画面。アドレスバーのとおり、CloudFrontのURL(`....cloudfront.net`)で開いている。

![ログイン画面](./images/step10_02_login.png)

ダッシュボード。今日の天気と、curlで追加したToDo「Step 10 の動作確認」が表示されている。

![ダッシュボード](./images/step10_03_dashboard.png)

ブラウザから、ToDo「Step10」を追加した画面。

![ToDoを追加した画面](./images/step10_04_todo.png)

## 5. 机上確認(設定画面)

基準を満たす設定になっていることを、コンソールの画面で示す。アカウントIDが写る部分は伏せている。

### スタック

ECRのスタックと本体のスタックが、どちらも `CREATE_COMPLETE` になっている。

![ECRのスタック](./images/step10_10_stack_ecr.png)

![本体のスタック](./images/step10_10_stack_ecs.png)

### イメージ(ECR)

タグ `cd22c80`(コミットのハッシュ)のイメージをpushした。pushの形式は、CPUの種類ごとのイメージをまとめる「目次」(Image Index)で、タグは目次に付いている。

![イメージの一覧](./images/step10_11_ecr_list.png)

![タグの詳細](./images/step10_11_ecr_detail.png)

脆弱性スキャンの結果は、目次ではなく、中のイメージ本体に付く。pushの7秒後にスキャンが終わり、重大1件・高10件・中2件が見つかった(対応は「7. 弱いところ」)。

![スキャンの結果](./images/step10_11_ecr_scan.png)

### 可用性: タスクが2つのAZで動き、ALBが正常なものだけに送る

frontendは1つ、backendは2つが実行中で、ALBのターゲットもその数だけ正常である。

![backendのサービス](./images/step10_12_service_backend.png)

![frontendのサービス](./images/step10_12_service_frontend.png)

backendのタスク2つが、別々のAZ(1aと1c)で動いていて、どちらも正常である。

![backendのタスク](./images/step10_13_tasks.png)

![backendのタスクのAZ](./images/step10_13_tasks_az.png)

ALBのターゲット2つが `Healthy` である。IPアドレスが `10.0.30.x` のほうは1aの、`10.0.31.x` のほうは1cのタスク用サブネットにいる。

![ターゲット](./images/step10_14_targets.png)

ヘルスチェックは、`/api/health` を10秒ごとに確かめ、2回続けて失敗したら切り離す。異常に気づくまで、約20秒である。

![ヘルスチェックの設定](./images/step10_15_healthcheck.png)

更新はローリングアップデートで、最小100%・最大200%である。新しいタスクが正常になってから古いタスクを止めるので、更新中もタスクが減らない。サーキットブレーカーが失敗を見張っていて、今回のデプロイは1分23秒で終わった。

![デプロイの設定](./images/step10_16_deploy.png)

### スケーリング: 2〜6個で、CPU使用率に応じて増減する

backendのタスク数は2〜6で、ステップスケーリングのポリシーが2つある。

![自動スケーリング](./images/step10_17_autoscaling.png)

`cpu-high` は、CPU使用率が70%を超える状態が2分続くと、タスクを1つ増やす。

![cpu-high のアラーム](./images/step10_18_alarm_high.png)

`cpu-low` は、30%を下回る状態が5分続くと、タスクを1つ減らす。今はCPU使用率が低いので「アラーム状態」になっているが、最小の2で止まっている。

![cpu-low のアラーム](./images/step10_18_alarm_low.png)

グラフの時刻はUTC(日本時間から9時間引いた時刻)である。

### DB

RDSはマルチAZで動いていて、プライマリは1aである(6章のフェイルオーバーのテストより前に撮った画面)。

![RDS](./images/step10_19_rds.png)

### ネットワーク: タスクはプライベートサブネットに置き、外へはAZごとのNAT Gatewayから出る

NAT Gatewayが2つ(AZごとに1つ)あり、どちらも `Available` である。

![NAT Gateway](./images/step10_20_nat.png)

タスク用サブネットのルートテーブルは、AZごとに別のNAT Gatewayを向いている(1aの `app-1` は `nat-0d7d...`、1cの `app-2` は `nat-0b44...`)。`10.0.0.0/16 → local` は、VPCの中どうしの通信の経路である。

![app-1のルート](./images/step10_21_routes_1.png)

![app-2のルート](./images/step10_21_routes_2.png)

backendのタスクの1つは、1cのタスク用サブネットにいて、プライベートIP(`10.0.31.63`)だけを持つ。パブリックIPは無い。

![タスクのネットワーク](./images/step10_22_task_network.png)

## 6. 追加のテスト

課題の確認に加えて、仕組みが実際に働くかを、止めたり増やしたりして確かめた。

| テスト | 確かめること | 期待する結果 | 結果 |
|---|---|---|---|
| backendのタスクを1つ止める | 一部が壊れても、APIが止まらない | `200` が続き、ECSが2つに戻す | `200` が途切れずに続いた。ECSは、止めたタスクと同じAZ(1c)に代わりを起動し、2つに戻した |
| frontendのタスクを止める | ECSの自動修復と、ALBがAPIをbackendへ直接送ること | 新しく開くと1〜2分エラーになり、そのあと戻る。開いている画面では、その間もToDoを追加できる | `503` は約30秒(01:00:08〜01:00:37)で、そのあと `200` に戻った。その間に、開いていた画面からToDoを追加できた |
| 負荷をかけて、CPU使用率を上げる | スケーリングの仕組み | CPU使用率が70%を超えた状態が2分続くと、backendが増える。負荷を止めると2つに戻る | CPU使用率が約86%になり、`cpu-high` がアラーム状態になって、backendが2つから3つ(01:28)、4つ(01:30)に増えた。負荷を止めて約7分後(01:40)に3つ、その6分後(01:46)に最小の2つに戻った |
| RDSをフェイルオーバーさせる | ヘルスチェックでDBを確かめない判断 | `/api/health` は `200` のままで、タスクは入れ替わらない。DBを使うAPIは1〜2分エラーになり、そのあと戻る | `/api/health` は `200` のままだった。DBを使うAPIは約15秒使えず(応答なしと `302`)、そのあと `200` に戻った |
| backendを止めずに更新する | ローリング更新 | 更新の間も `200` が続く | 新しいタスク2つを1aと1cに起動し、正常になってから古い2つを止めた。約2分で完了した。その間、`200` が途切れずに続いた |
| ALBに直接アクセスする | 入口がCloudFrontだけであること | 届かない(タイムアウト) | ALBのDNS名はプライベートIP(`10.0.10.x` と `10.0.11.x`)になり、Macからの接続は10秒でタイムアウトした |
| 1aのタスク用サブネットの通信を止める | 片方のAZのタスクがつながらなくなっても、APIが止まらないこと。ALBとECSが、異常なタスクを見つけて入れ替えること | 約20秒で、ALBが1aのタスクを切り離し、`200` に戻る。ECSが代わりを起動する | 4回(約24秒)`000` になり、そのあとは `200` が続いた。ECSは、代わりを1cに起動してから1aのタスクを止め、約1分で正常なタスクを2つに戻した |

スケーリングのテストでは、最初にCPU高のアラームの状態を手動で「アラーム」に変えたが、タスクは増えなかった。そのため、実際に負荷をかけて確かめた(下の「負荷をかけて、CPU使用率を上げる」)。

### backendのタスクを1つ止める

Macから1秒ごとに `/api/health` を呼びながら、backendのタスクを1つ止めた。`200` は一度も途切れなかった。次の画像は、入れ替わりの途中である。止めたタスク(1c)が「非アクティブ化中」、残ったタスク(1a)が「実行中」、ECSが自動で起動した代わりのタスク(1c)が「アクティブ化中」になっている。1aに1つ残っているので、ECSはAZのバランスを保つように、代わりを1cに置いた。

![backendのタスクの入れ替わり](./images/step10_30_stop_backend_tasks.png)

### frontendのタスクを止める

Macから1秒ごとに画面(`/login`)を呼びながら、1つしかないfrontendのタスクを止めた。01:00:08から `503` になり、その間に、開いたままのダッシュボードからToDo「フロント削除後の追加予定」を追加できた。画面のプログラムはブラウザで動き、APIはALBからbackendへ直接届くためである。

![frontendが止まっている間の画面とターミナル](./images/step10_31_stop_frontend.png)

ECSが代わりのタスクを起動し、01:00:38に `200` に戻った。画面を新しく開けなかったのは、約30秒だった。

![200に戻ったターミナル](./images/step10_31_stop_frontend_curl.png)

止めたタスクは「停止済み」になり、ECSが起動した新しいタスクが「実行中」になっている。

![frontendのタスクの入れ替わり](./images/step10_31_stop_frontend_tasks.png)

### backendを止めずに更新する

コードを更新したときと同じ入れ替えを、ECSにやり直させた(`aws ecs update-service --force-new-deployment`)。最小100%・最大200%の設定なので、ECSは先に新しいタスクを起動し、正常になってから古いタスクを止める。一覧の「停止済み」の1つは、1つ目のテストで止めたタスクである。

1. 新しいタスクの1つ目(1c)が実行中になり、2つ目(1a)が保留中。古い2つも実行中のままである

![入れ替えの始まり](./images/step10_32_rolling_1.png)

2. 新しい2つがどちらも実行中になり、古いタスクの1つ(1c)を止め始めた

![新しい2つが実行中になった](./images/step10_32_rolling_2.png)

3. 古い2つがどちらも「非アクティブ化中」になり、デプロイのステータスが「成功」になった。新しいタスクも、1aと1cに1つずつ置かれている

![入れ替えの完了](./images/step10_32_rolling_3.png)

始めてから完了まで約2分で、その間、Macのループは `200` が途切れずに続いた。

### RDSをフェイルオーバーさせる

DBのプライマリを、スタンバイに切り替えた(`aws rds reboot-db-instance --force-failover`)。Macからは、1秒ごとに疎通(`/api/health`)と、DBを使うAPI(`/api/tasks`)を呼んだ。

![フェイルオーバー中のターミナル](./images/step10_33_rds_curl.png)

- `health` は、ずっと `200` のままだった。ヘルスチェックでDBを確かめないので、ALBはタスクを異常と判定せず、ECSもタスクを入れ替えない
- `tasks` は、01:12:05に応答が無くなり(`000` は5秒で諦めた印)、01:12:12〜01:12:18は `302`(ログイン画面への誘導)になった。01:12:19からは `200` に戻った。DBを使うAPIが使えなかったのは、約15秒だった
- `302` になったのは、backendがログインの確認でDBに問い合わせ、そのエラーを「ログインしていない」と同じ扱いにしているためである。画面は `302` を未ログインとみなすので、切り替え中に開いている画面がログイン画面へ移ってしまう。このテストで見つかった弱点である(「7. 弱いところ」)

### 負荷をかけて、CPU使用率を上げる

最初は、`cpu-high` のアラームの状態を手動で「アラーム」に変えて試したが、タスクは増えなかった。ステップスケーリングは、アラームの状態だけでなく、実際のCPU使用率を見て、何個増やすかを決めるためである。増やす段階は「70%以上」だけなので、実際の値(0.4%)ではどの段階にも当たらず、何もしなかった。

そこで、Macから `ab`(負荷をかける道具)で、`/api/tasks` に同時に50本ずつリクエストを送り続けた。1回目(5分)は、CPU使用率が70%を超えたところで負荷が終わったので、10分の予定でかけ直し、4つに増えたのを確かめてから止めた。2回目は約4分(236秒)で138,946件を送り、1秒あたり約587件、失敗は0件だった。この負荷で、backend 2つ(それぞれ0.25 vCPU)のCPU使用率が約86%になった。

![CPU使用率が70%を超えた](./images/step10_34_cpu_rise.png)

70%を超えた状態が2分続き、`cpu-high` が「アラーム状態」になった。グラフの下の帯の、16:17ごろ(日本時間1:17ごろ)の赤い線2本は、手動でアラーム状態にした跡である。

![cpu-high がアラーム状態になった](./images/step10_34_cpu_high.png)

01:28に、backendの目標のタスク数が2から3になり、新しいタスクが1aに起動した。

![backendが3つに増えた](./images/step10_34_scale_out.png)

負荷が続いたので、2分後(01:30)にさらに1つ増えて4つになった。1aと1cに2つずつ置かれている。

![backendが4つに増えた](./images/step10_34_scale_out_4.png)

負荷を止めてから約7分後(01:40)、CPU使用率が30%未満の状態が5分続いたので、`cpu-low` がタスクを1つ減らし、目標の数が3つになった(5分の判定に、CPU使用率のデータが届くまでの遅れが加わる)。止めるタスク(1a)は「プロビジョニング解除中」になっている。

![backendが3つに減った](./images/step10_34_scale_in_3.png)

その6分後(01:46)に、もう1つ減って最小の2つに戻った(画像は01:51に撮った)。残ったタスクは1aと1cに1つずつで、減らすときもAZのバランスが保たれている。

![backendが2つに戻った](./images/step10_34_scale_in_2.png)

増減の記録を、CloudShellで確かめた。時刻はUTC(日本時間は9時間足す)である。

```
$ aws application-autoscaling describe-scaling-activities --region ap-northeast-1 --service-namespace ecs --resource-id service/personal-calendar-ecs/backend --max-items 6 --no-cli-pager --query 'ScalingActivities[].[StartTime,Description,Cause]' --output text
2026-12-02T16:46:11.072000+00:00        Setting desired count to 2.     monitor alarm personal-calendar-ecs-backend-cpu-low in state ALARM triggered policy personal-calendar-ecs-backend-scale-in
2026-12-02T16:40:11.138000+00:00        Setting desired count to 3.     monitor alarm personal-calendar-ecs-backend-cpu-low in state ALARM triggered policy personal-calendar-ecs-backend-scale-in
2026-12-02T16:30:56.622000+00:00        Setting desired count to 4.     monitor alarm personal-calendar-ecs-backend-cpu-high in state ALARM triggered policy personal-calendar-ecs-backend-scale-out
2026-12-02T16:28:56.693000+00:00        Setting desired count to 3.     monitor alarm personal-calendar-ecs-backend-cpu-high in state ALARM triggered policy personal-calendar-ecs-backend-scale-out
```

| 日本時間 | 目標のタスク数 | きっかけ |
|---|---|---|
| 01:28:56 | 2 → 3 | `cpu-high`(70%超が2分続いた) |
| 01:30:56 | 3 → 4 | `cpu-high`(まだ70%超) |
| 01:40:11 | 4 → 3 | `cpu-low`(30%未満が5分続いた) |
| 01:46:11 | 3 → 2 | `cpu-low`(まだ30%未満。最小の2なので、ここで止まる) |

増える間隔は2分、減る間隔は6分だった。1つ増やしたあとの60秒(減らしたあとは300秒)は、次の増減をしない(クールダウン)。アラームは、アラーム状態の間、1分ごとにポリシーを呼ぶ。待ち時間がちょうど明ける時刻の呼び出しでは動かず、その次の呼び出しで動いたため、待ち時間より1分長い間隔になったとみられる。

### ALBに直接アクセスする

ALBのDNS名(`internal-...elb.amazonaws.com`)を、Macから直接呼んだ。DNS名は、ALB用サブネットのプライベートIP(`10.0.10.117` と `10.0.11.174`)に変わる。インターネットからこのアドレスに届く経路は無いので、`curl` は10秒でタイムアウトした。アプリに届く入口は、CloudFront(VPCオリジン)だけである。画像では、手元のプロンプトと、手元のDNSサーバーのアドレスを伏せている。

![ALBに直接アクセスした結果](./images/step10_35_alb_direct.png)

### 1aのタスク用サブネットの通信を止める

AZそのものを止めることはできない。そこで、1aのタスク用サブネット(`app-1`)に、すべての通信を拒否するネットワークACLを手で付けた。1aにあるbackendのタスクは、ALBからも、NAT GatewayやRDSからも切り離される。ALB・NAT Gateway・RDSの1a側は止めていないので、AZの障害のうち「1aのタスクが一斉につながらなくなる」部分を再現したことになる。

Macから1秒ごとに `/api/health` を呼びながら(5秒で諦める)、11:04にネットワークACLを付けた。11:04:14から11:04:32までの4回が `000` になり、11:04:38からは `200` が続いた。APIが応答しなかったのは、約24秒である。

![ネットワークACLを付けたときのターミナル](./images/step10_36_curl.png)

ECSのイベント(CloudShellで取得)と、Macのループの結果を、日本時間で並べた。

| 日本時間 | 起きたこと |
|---|---|
| 11:04:14 | Macで最初の `000`。ネットワークACLが効き始めた |
| 11:04:38 | Macで `200` に戻った。ALBが1aのタスクを異常と判定し、1cのタスクだけに送るようになった |
| 11:05:03 | ECSが、代わりのタスクを1cに起動した(「異常な状態のため、タスクを1つ置き換えた」) |
| 11:05:23 | 新しいタスクを、ALBのターゲットに登録した |
| 11:05:32 | ECSが、1aのタスクを止め始めた(理由は、ALBのヘルスチェックの失敗。`Request timed out`) |
| 11:05:42 | 1aのタスクをターゲットから外し、処理中の通信が終わるのを30秒待った |
| 11:05:52 | 安定した状態になった。backendは1cに2つ |
| 11:07:18 | 1aのタスクが停止した(停止理由は `Task failed ELB health checks`) |

<details>
<summary>ECSのイベントと停止理由(CloudShellの出力。時刻はUTC。アカウントIDは置き換えた)</summary>

```
$ aws ecs describe-services --region ap-northeast-1 --cluster personal-calendar-ecs --services backend --no-cli-pager --query 'services[0].events[:25].[createdAt,message]' --output text | sed -E 's/:[0-9]{12}:/:ACCOUNT_ID:/g'
2026-12-03T02:05:52.677000+00:00        (service backend) has reached a steady state.
2026-12-03T02:05:42.746000+00:00        (service backend) deregistered 1 targets in (target-group arn:aws:elasticloadbalancing:ap-northeast-1:ACCOUNT_ID:targetgroup/personal-calendar-ecs-backend/f8c344f94beedd31)
2026-12-03T02:05:42.684000+00:00        (service backend, taskSet ecs-svc/1189395751637559956) has begun draining connections on 1 tasks.
2026-12-03T02:05:42.678000+00:00        (service backend) deregistered 1 targets in (target-group arn:aws:elasticloadbalancing:ap-northeast-1:ACCOUNT_ID:targetgroup/personal-calendar-ecs-backend/f8c344f94beedd31)
2026-12-03T02:05:32.884000+00:00        (service backend) has stopped 1 running tasks: (task 9e041b9cc8c34ee5ae10e6aa8f96eba0).
2026-12-03T02:05:32.846000+00:00        (service backend) (task 9e041b9cc8c34ee5ae10e6aa8f96eba0) (port 8080) is unhealthy in (target-group arn:aws:elasticloadbalancing:ap-northeast-1:ACCOUNT_ID:targetgroup/personal-calendar-ecs-backend/f8c344f94beedd31) due to (reason Request timed out).
2026-12-03T02:05:23.305000+00:00        (service backend) registered 1 targets in (target-group arn:aws:elasticloadbalancing:ap-northeast-1:ACCOUNT_ID:targetgroup/personal-calendar-ecs-backend/f8c344f94beedd31)
2026-12-03T02:05:03.364000+00:00        (service backend) has started 1 tasks: (task 40a22e49f487494a8c846c99fbd88051). Amazon ECS replaced 1 tasks due to an unhealthy status.
(これより前は、前日のテストのイベント)

$ aws ecs describe-tasks --region ap-northeast-1 --cluster personal-calendar-ecs --no-cli-pager --tasks $(aws ecs list-tasks --region ap-northeast-1 --cluster personal-calendar-ecs --service-name backend --desired-status STOPPED --query 'taskArns' --output text) --query 'tasks[].[availabilityZone,stoppedAt,stoppedReason]' --output text | sed -E 's/:[0-9]{12}:/:ACCOUNT_ID:/g'
ap-northeast-1a 2026-12-03T02:07:18.712000+00:00        Task failed ELB health checks in (target-group arn:aws:elasticloadbalancing:ap-northeast-1:ACCOUNT_ID:targetgroup/personal-calendar-ecs-backend/f8c344f94beedd31)
```

</details>

11:07には、ALBのターゲットは2つとも1c(`10.0.31.x`)で `Healthy` だった。1aのタスク(`10.0.30.x`)は外れている。画像では、アカウントIDを含むARNを伏せている。

![11:07のターゲット](./images/step10_36_targets.png)

11:15のbackendのタスク。1cに2つが実行中で、1aのタスクは停止済みである。

![11:15のbackendのタスク](./images/step10_36_tasks.png)

分かったこと:

- コンテナ自身のヘルスチェックは、中から自分(`127.0.0.1`)を確かめるだけなので、通信が切れても正常のままだった。つながらないタスクに気づけたのは、外から確かめるALBのヘルスチェックがあるためである
- ECSは、先に代わりを起動し、そのあとで異常なタスクを止めた。最大200%の設定なので、一時的に3つ(元の2つと代わり)になってよい。異常の判定から約1分で、正常なタスクが2つに戻った
- 代わりは1cに置かれ、1aでの起動は一度も試さなかった。ただし、代わりを起動した時点では1aのタスクがまだ動いていて、数の上では1aと1cが1つずつだった。ECSが1cを選んだ理由は分からない
- 時間の都合で、ネットワークACLを外したあと、ECSの「AZの再配置」で1aにタスクが戻るところまでは確かめていない

## 7. 弱いところと、本番ならどうするか

| 弱いところ | 起きること | 本番なら |
|---|---|---|
| frontendが1つ | 落ちると、代わりが起動するまで(テストでは約30秒)、画面を新しく開けない | AZごとに1つ置く |
| DBが小さく(db.t4g.micro)、書き込めるのも1台だけ | backendを6つに増やしても、先にDBが詰まりうる | DBを大きくする。読み取りを別のDBに分ける |
| 増えるのが遅い | CPU 70%超が2分続いてから増え始め、そのあとも2分に1つずつしか増えない(テストでは01:28に3つ、01:30に4つ)。処理の重さがDB待ちなら、CPUが上がらず増えないこともある | 一度に複数増やす。リクエスト数を基準にする |
| 異常を人に知らせない | アラームはスケーリング用だけで、障害が起きても通知が来ない | エラー(5xx)や異常なタスクの数にアラームを付けて通知する |
| つながらないタスクに気づくまで、約20秒かかる | その間に、そのタスクへ送られたリクエストは応答が返らない(テストでは約24秒で、4回が `000`) | ヘルスチェックの間隔を短くする(最短5秒)。短すぎると、一時的な遅れでも切り離されるので、釣り合いを見て決める |
| 消えたら戻せない | バックアップは1日分で、削除保護も無い。スタックを消すとDBも消える | 保持期間を延ばし、削除保護を有効にする |
| CloudFront → ALBが暗号化されない | 経路はAWSの中だが、HTTPで通る | 独自ドメインと証明書を用意して、HTTPSにする |
| DBの切り替え中に、ログイン画面へ戻される | backendが、ログインの確認でのDBのエラーを「ログインしていない」と同じ扱いにしている。RDSのフェイルオーバーのテストで、約15秒 `302` が返った | DBのエラーのときは `503` を返し、画面は少し待ってから再試行する |
| イメージに既知の脆弱性がある | スキャンで重大1件・高10件が見つかった(ベースイメージのAlpineに含まれる部品) | ベースイメージを更新して作り直す。CIでスキャンの結果を確かめ、重大なものがあれば止める |

費用は、1時間あたり約$0.25である(大きいのは、NAT Gateway 2つとRDSのマルチAZ)。個人用のアプリには大きすぎる構成で、学習用に短時間だけ動かすから成り立つ。発表が終わったら削除する。

## 8. まとめ

### 苦労したこと

- MacからAWS CLIにログインできなかったため、AWSの操作はCloudShell、イメージのビルドはMacと、作業する場所を分けた。ECRにログインするためのパスワードは、ファイルでMacに受け渡した
- 1回目のスタック作成が、RDSの作成で失敗した。CloudFormationのイベントから、DBのパスワードの末尾に改行が入っていたことを突き止め、改行が入らない方法で作り直した
- ECRで、pushのたびにスキャンする設定にしたのに、タグの画面には「スキャンが見つかりません」と出た。Image Indexの形でpushしたため、スキャンの結果は、タグの付いていないイメージ本体のほうに付いていた
- ALBはNext.jsと違ってパスを読み替えないため、Goでも `/api/login` を受け付けるようにした

### 工夫したこと

- frontendとbackendを分け、ALBがAPIをbackendへ直接送る形にした。frontendが1つでも、APIは止まらない
- メンタリングでのフィードバックを受けて、タスクをプライベートサブネットに移した。NAT GatewayはAZごとに置き、片方のAZが止まっても、もう片方でタスクを起動できるようにした
- ヘルスチェックでDBを確かめないようにし、RDSの切り替えで全台が入れ替わる事故を防いだ
- イメージのタグをコミットのハッシュにして上書きを禁止し、動いているコードを特定できるようにした

### 学んだこと

- APIを呼んでいるのは、frontendのサーバーではなくブラウザである。Step 8では、1台のEC2の中でNext.jsがAPIを中継していたため、これが見えにくかった
- VPCはAZをまたぐ1つのネットワークで、サブネットはVPCとAZが重なる部分である。AZが止まったときに切り替えるのはVPCではなく、ALB・ECS・RDSである
- ECRそのものは単純で、つまずくのはその周り(ログイン、CPUの種類、イメージを取りに行く経路、作る順番)である
- 強い構成ほど費用がかかる。NAT Gatewayを2つにするかどうかのように、可用性と費用の釣り合いを考えて決める必要がある
- ステップスケーリングは、アラームの状態だけでなく、実際の値を見て何個増やすかを決める。アラームの状態を手で変えるだけでは試せず、実際に負荷をかける必要があった
- 脆弱性スキャンの結果は、件数だけで判断しない。重大の1件は、gdalという別のソフトに同梱されたzlibの話で、このアプリに関係するかは、中身を読んで判断する必要がある
- コンテナ自身のヘルスチェックは、中から自分を確かめるだけなので、通信が切れても正常のままである。外から確かめるALBのヘルスチェックがあって初めて、つながらないタスクを見つけて切り離せる
