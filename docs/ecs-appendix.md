# Step 10 付録: 設定画面とテストの詳細

[レポート](./ecs-presentation.md)に載せなかった設定画面と、追加のテストの詳しい手順である。アカウントIDなどが写る部分は伏せている。

## そのほかの設定画面

### スタック

ECRのスタックと本体のスタックが、どちらも `CREATE_COMPLETE` になっている。

![ECRのスタック](./images/step10_10_stack_ecr.png)

![本体のスタック](./images/step10_10_stack_ecs.png)

### イメージ(ECR)のタグとスキャン

pushの形式は、CPUの種類ごとのイメージをまとめる「目次」(Image Index)で、タグは目次に付いている。

![タグの詳細](./images/step10_11_ecr_detail.png)

脆弱性スキャンの結果は、目次ではなく、中のイメージ本体に付く。pushの7秒後にスキャンが終わり、重大1件・高10件・中2件が見つかった。

![スキャンの結果](./images/step10_11_ecr_scan.png)

### サービスとタスク

frontendは1つ、backendは2つが実行中である。

![backendのサービス](./images/step10_12_service_backend.png)

![frontendのサービス](./images/step10_12_service_frontend.png)

backendのタスク2つが、どちらも正常である。

![backendのタスク](./images/step10_13_tasks.png)

### デプロイの設定

更新はローリングアップデートで、最小100%・最大200%である。新しいタスクが正常になってから古いタスクを止めるので、更新中もタスクが減らない。サーキットブレーカーが失敗を見張っていて、今回のデプロイは1分23秒で終わった。

![デプロイの設定](./images/step10_16_deploy.png)

### ネットワーク: タスクはプライベートサブネットに置き、外へはAZごとのNAT Gatewayから出る

NAT Gatewayが2つ(AZごとに1つ)あり、どちらも `Available` である。

![NAT Gateway](./images/step10_20_nat.png)

タスク用サブネットのルートテーブルは、AZごとに別のNAT Gatewayを向いている(1aの `app-1` は `nat-0d7d...`、1cの `app-2` は `nat-0b44...`)。`10.0.0.0/16 → local` は、VPCの中どうしの通信の経路である。

![app-1のルート](./images/step10_21_routes_1.png)

![app-2のルート](./images/step10_21_routes_2.png)

backendのタスクの1つは、1cのタスク用サブネットにいて、プライベートIP(`10.0.31.63`)だけを持つ。パブリックIPは無い。

![タスクのネットワーク](./images/step10_22_task_network.png)

## 追加のテストの詳細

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
- `302` になったのは、backendがログインの確認でDBに問い合わせ、そのエラーを「ログインしていない」と同じ扱いにしているためである。画面は `302` を未ログインとみなすので、切り替え中に開いている画面がログイン画面へ移ってしまう。このテストで見つかった弱点である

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
