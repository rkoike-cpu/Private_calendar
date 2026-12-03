# Step 10(ECS)の全体像

Step 10で作る構成を、図でまとめたページである。図はMermaidで書いてあり、GitHubで開くと図として表示される。

- 構築の手順: [`infra/ecs/README.md`](../infra/ecs/README.md)
- テンプレート: [`infra/ecs/ecr.yaml`](../infra/ecs/ecr.yaml)、[`infra/ecs/personal-calendar-ecs.yaml`](../infra/ecs/personal-calendar-ecs.yaml)

## 1. アーキテクチャ

```mermaid
flowchart TB
    user["ブラウザ / curl"]
    ext["外部のAPI<br/>天気・プッシュ通知"]

    subgraph aws["AWS 東京リージョン"]
        cf["CloudFront<br/>HTTPSの終端"]
        ecr[("ECR<br/>イメージの置き場")]
        ssm[("Parameter Store<br/>パスワード・APIキー")]
        cw["CloudWatch<br/>ログ・アラーム"]

        subgraph vpc["VPC 10.0.0.0/16(2つのAZにまたがる)"]
            igw["Internet Gateway"]
            subgraph snPub["パブリックサブネット"]
                nat["NAT Gateway<br/>AZごとに1つ"]
            end
            subgraph snAlb["プライベートサブネット: ALB用"]
                alb["内部向けALB<br/>パスで振り分ける"]
            end
            subgraph snApp["プライベートサブネット: タスク用"]
                fe["frontendサービス<br/>Next.js :3000<br/>タスク × 1(固定)"]
                be["backendサービス<br/>Go :8080<br/>タスク × 2〜6"]
            end
            subgraph snDb["プライベートサブネット: DB用"]
                rds[("RDS PostgreSQL<br/>マルチAZ")]
            end
        end
    end

    user -->|"HTTPS"| cf
    cf -->|"VPCオリジン<br/>インターネットを通らない"| alb
    alb -->|"それ以外(画面)"| fe
    alb -->|"/api/* と /auth/google/*"| be
    be -->|"5432"| rds
    be -->|"外向きの通信"| nat
    nat --> igw
    igw --> ext
    ecr -.->|"起動時にイメージを取得"| fe
    ecr -.->|"起動時にイメージを取得"| be
    ssm -.->|"起動時に環境変数で渡す"| be
    be -.->|"CPU使用率"| cw
    cw -.->|"タスク数を増減"| be
```

- **Step 8のEC2を、ECSのサービス2つに置き換えた**。CloudFront・ALB・RDSは、Step 8と同じ定義である
- **ALBがパスで振り分ける**。`/api/*` と `/auth/google/*` はGo(backend)へ直接送り、それ以外の画面はNext.js(frontend)へ送る
- **backendだけが、CPU使用率に応じて2〜6個に増減する**。frontendは1個で固定する。サービスを分けたので、画面とAPIの数を別々に決められる(本来はfrontendも可用性のために2個が望ましい。理由は「9. 設計で選んだこと」)
- **タスクはプライベートサブネットに置き、パブリックIPを持たせない**。外への通信は、AZごとのNAT Gatewayを通る。天気APIなどの呼び出しのほか、ECRからのイメージの取得、Parameter Storeからの秘密情報の読み込み、CloudWatch Logsへのログの送信も、この経路を通る(理由は「9. 設計で選んだこと」)
- **タスクはFargateで動かす**。サーバー(EC2)の管理は要らない

### VPC・AZ・サブネットの関係

- **VPCは「自分専用のネットワーク全体」**。リージョンの中に作り、リージョン内のすべてのAZにまたがる。今回のアドレスの範囲は10.0.0.0/16(約6万5千個)。ほかのVPCやインターネットとは、何もしなければつながらない
- **AZは「場所」**。リージョンの中にある、建物や電源が別々のデータセンターのまとまりで、障害に備えて分ける単位である。1つが止まっても、ほかは動き続ける
- **サブネットは「VPCの中の区画」**。VPCのアドレスの範囲を切り分けて、1つのAZに置いたものである。区画ごとに「どこへ出られるか」という通信の決まりを付け、役割で分ける
- **サブネットは必ず1つのAZの中に作り、AZをまたぐことはできない**。逆に、1つのAZには複数のサブネットを作れる(今回はAZごとに4つ)。そのため、2つのAZに置きたい役割には、AZごとにサブネットが1つずつ要る
- **サブネット同士は、AZが違っても最初から通信できる**。どのルートテーブルにも、VPCの中(10.0.0.0/16)宛てをVPCの中へ送る行(`local`)があるためである。誰が誰に届くかを絞っているのは、サブネットではなくセキュリティグループである

**VPCは、複数のAZを1つのネットワークにまとめる土台である**。AZが違っても、同じアドレスの範囲の中で通信でき、同じセキュリティグループの決まりが使える。ただし、AZが止まったときに別のAZへ切り替えるのは、VPCではない。VPCの上で動くALB(止まったAZのタスクに送らなくなる)・ECS(生きているAZにタスクを起動し直す)・RDS(スタンバイをプライマリに切り替える)が、それぞれ切り替える(「4. 可用性」)。これらに複数のAZのサブネットを渡しておくことで、切り替え先の候補ができる。

AZはAWSの物理的な場所で、VPCは自分で作る論理的なネットワークである。サブネットは、その2つが交わるところ(VPCの一部を、あるAZに置いたもの)にあたる。そのため、サブネットを作るときは、どのVPCの中か、どのAZか、VPCのアドレスのどこを使うか、の3つを指定する(テンプレートの `AppSubnet1` から抜粋)。

```yaml
AppSubnet1:
  Type: AWS::EC2::Subnet
  Properties:
    VpcId: !Ref Vpc                           # どのVPCの中か
    AvailabilityZone: !Ref AvailabilityZone1  # どのAZか
    CidrBlock: 10.0.30.0/24                   # VPCの範囲(10.0.0.0/16)のどこを使うか
```

今回の構成は、AZ×役割の表になっている。構成図([`ecs-architecture.drawio`](./ecs-architecture.drawio))では、横長の枠2つがAZ、その中の4つの列がサブネットである。なお、構成図はVPCの枠の中にAZの枠を描いているが、VPCがAZを含んでいるわけではない。AZはAWSの物理的な場所で、ほかのVPCとも共有している。図のAZの枠は、「このVPCのうち、そのAZにある部分」を表している。

| | パブリック | プライベート(ALB) | プライベート(アプリ) | プライベート(DB) |
|---|---|---|---|---|
| AZ ap-northeast-1a | 10.0.0.0/24 | 10.0.10.0/24 | 10.0.30.0/24 | 10.0.20.0/24 |
| AZ ap-northeast-1c | 10.0.1.0/24 | 10.0.11.0/24 | 10.0.31.0/24 | 10.0.21.0/24 |
| 置くもの | NAT Gateway | ALB | ECSのタスク | RDS |

**パブリックかプライベートかは、ルートテーブルで決まる**。サブネットに付けたルートテーブルの `0.0.0.0/0`(インターネット宛て)の行き先で決まり、サブネットの名前やAZでは決まらない。

| 種類 | `0.0.0.0/0` の行き先 | 今回のサブネット |
|---|---|---|
| パブリック | Internet Gateway(外とやりとりできる) | NAT用 |
| プライベート(外へ出られる) | NAT Gateway(外へは出られるが、外からは届かない) | アプリ用 |
| プライベート(外への経路なし) | なし(VPCの中だけ) | ALB用・DB用 |

アプリ用のルートテーブルだけは、AZごとに分けている。行き先のNAT GatewayがAZごとにあるためである。パブリック用のルートテーブル1つと、ALB用・DB用で共有するルートテーブル1つは、どちらもAZをまたいで使っている。

**リソースを作るときは、AZではなくサブネットを指定する**。サブネットがAZに属しているので、置いた場所のAZも決まる。

| 複数のサブネット(AZ)を受け取るもの | 1つのサブネット(AZ)に置かれるもの |
|---|---|
| ALB(AZごとに実体が置かれる。2つ以上のAZが必須) | NAT Gateway(だからAZごとに1つずつ作った) |
| RDS(DB用サブネット2つの中から、プライマリとスタンバイの置き場所が決まる) | ECSのタスク1つ1つ |
| ECSのサービス(指定したサブネットの中に、タスクを分散して置く) | |

**決めることは、単位ごとに分かれている**。

| 単位 | 決めること | 今回の例 |
|---|---|---|
| VPC | アドレスの範囲全体と、インターネットとの出入り口(Internet GatewayはVPCに1つで、AWS側で冗長化されている) | 10.0.0.0/16、Internet Gateway |
| サブネット | 置くAZ、使うアドレスの範囲、付けるルートテーブル(どこへ出られるか) | /24のサブネット8つ |
| リソース | 付けるセキュリティグループ(誰から受け付けるか) | ALB・frontend・backend・RDSのセキュリティグループ |

ルートテーブルとセキュリティグループは、どちらもVPCの中に作る部品である。ルートテーブルはサブネットに、セキュリティグループは個々のリソースに付ける。CloudFront・ECR・Parameter Store・CloudWatchは、VPCの外にある。

## 2. ファイルとAWSの対応

```mermaid
flowchart LR
    subgraph code["リポジトリ"]
        dfb["Dockerfile"]
        dff["frontend/Dockerfile"]
        y1["infra/ecs/ecr.yaml"]
        y2["infra/ecs/personal-calendar-ecs.yaml"]
    end

    subgraph made["できるもの"]
        imgB["backendのイメージ"]
        imgF["frontendのイメージ"]
        repo[("ECRのリポジトリ × 2")]
        stack["VPC・RDS・ALB・CloudFront<br/>ECS・オートスケーリング"]
    end

    dfb -->|"Macでビルド"| imgB
    dff -->|"Macでビルド"| imgF
    imgB -->|"push"| repo
    imgF -->|"push"| repo
    y1 -->|"CloudShellから作成"| repo
    y2 -->|"CloudShellから作成"| stack
    repo -.->|"タスクが起動時に取得"| stack
```

| ファイル | 役割 |
|---|---|
| `Dockerfile` / `frontend/Dockerfile` | Step 9と同じ。イメージはMacでビルドし、ECRにpushする |
| `infra/ecs/ecr.yaml` | イメージの置き場(ECRのリポジトリ2つ)を作る |
| `infra/ecs/personal-calendar-ecs.yaml` | それ以外のすべて(ネットワーク・RDS・ALB・CloudFront・ECS・オートスケーリング)を作る |
| `internal/handler/handler.go` | Goが `/api/login` と `/api/logout` も受け付けるようにした。ALBは、Next.jsのようにパスを読み替えないため |
| `frontend/next.config.ts` | 変更はコメントだけ。Next.jsの転送(rewrites)はローカルとComposeで使い、AWSでは使われない |

## 3. リクエストの流れ

```mermaid
sequenceDiagram
    autonumber
    participant B as ブラウザ
    participant CF as CloudFront
    participant ALB
    participant FE as frontend (Next.js)
    participant BE as backend (Go)
    participant DB as RDS

    B->>CF: GET /login (画面)
    CF->>ALB: VPCオリジン経由で転送
    ALB->>FE: どのルールにも当たらないので、frontendへ
    FE-->>B: HTMLとJavaScript

    B->>CF: POST /api/login (合言葉)
    CF->>ALB: 転送
    ALB->>BE: /api/* なので、backendへ
    BE->>DB: セッションを保存
    BE-->>B: Cookie (viewer_session) を発行

    B->>CF: GET /api/tasks (Cookie付き)
    CF->>ALB: 転送
    ALB->>BE: /api/* なので、backendへ
    BE->>DB: セッションを確かめて、ToDoを読む
    BE-->>B: ToDoの一覧 (JSON)
```

画面もAPIも同じドメイン(`*.cloudfront.net`)から届くため、Cookieはファーストパーティのまま使える。ログインのセッションはDBにあるので、どのbackendのタスクが受けても同じ結果になる。

## 4. 可用性: タスクが壊れてもAPIが止まらない仕組み

### AZへの配置

```mermaid
flowchart TB
    alb["ALB(両方のAZに置かれる)"]

    subgraph aza["AZ: ap-northeast-1a"]
        fe1["frontendタスク(1つだけ)"]
        be1["backendタスク"]
        nat1["NAT Gateway"]
        db1[("RDS スタンバイ")]
    end

    subgraph azc["AZ: ap-northeast-1c"]
        be2["backendタスク"]
        nat2["NAT Gateway"]
        db2[("RDS プライマリ")]
    end

    alb --> fe1
    alb --> be1
    alb --> be2
    be1 --> db2
    be2 --> db2
    db2 -.->|"同期でコピー"| db1
    fe1 -.->|"外への通信"| nat1
    be1 -.-> nat1
    be2 -.->|"外への通信"| nat2
```

backendのタスクは、2つのAZに分かれて置かれる。片方のAZが止まっても、もう片方のタスクがAPIの応答を続ける。

NAT GatewayもAZごとに置き、各AZのタスクは同じAZのNAT Gatewayから外へ出る。片方のAZが止まっても、もう片方のAZのタスクは外部APIを呼べ、新しいタスクも起動できる(イメージの取得や秘密情報の読み込みもNAT Gatewayを通るため)。

frontendのタスクは1つなので、どちらか一方のAZで動く。そのタスクやAZに障害が起きると、ECSが代わりのタスクを起動するまで(1〜2分の見込み)、画面を新しく開いたり、再読み込みしたりできなくなる。すでに開いている画面は使い続けられる。本来はAZごとに1つ置くのが望ましい(理由は「9. 設計で選んだこと」)。

RDSのプライマリがどちらのAZになるかは、作成時に決まる。障害が起きると、スタンバイが自動でプライマリに切り替わる。

### タスクが壊れたとき

```mermaid
sequenceDiagram
    participant ALB
    participant A as backendタスクA
    participant B as backendタスクB
    participant ECS

    loop 10秒ごと
        ALB->>A: GET /api/health
        ALB->>B: GET /api/health
    end
    Note over A: 障害で応答しなくなる
    ALB->>A: GET /api/health → 応答なし (1回目)
    ALB->>A: GET /api/health → 応答なし (2回目)
    Note over ALB: Aを異常と判定し、Aへの振り分けをやめる<br/>この間のリクエストはBが受ける
    ECS->>A: Aを止める
    ECS->>ECS: 代わりのタスクを起動する
    Note over ECS: 新しいタスクのヘルスチェックが2回続けて成功すると、振り分けの対象になる
```

| 設定 | 値 | 意味 |
|---|---|---|
| ALBのヘルスチェック | backendは `/api/health`、frontendは `/login`。10秒ごと | 2回続けて失敗したタスクには振り分けない(約20秒で切り離す) |
| コンテナのヘルスチェック | backendは `/api/health`、frontendは `/login`。ECSがコンテナの中から10秒ごとに確認する | 3回続けて失敗すると、ECSがタスクを入れ替える |
| 起動直後の猶予 | 60秒 | 起動中のタスクを、異常と判定して入れ替えない |
| 更新のしかた | 最小100%・最大200% | 新しいタスクが正常になってから、古いタスクを止める |
| サーキットブレーカー | 有効(ロールバックあり) | 新しい版が起動に失敗し続けたら、元の版に戻す |
| AZの再配置 | 有効 | タスクがAZ間で偏ったら、均等に戻す |
| NAT Gateway | AZごとに1つ | 片方のAZが止まっても、もう片方のAZのタスクが外と通信でき、代わりのタスクも起動できる |

## 5. スケーリング: 負荷に合わせて増減する仕組み

```mermaid
flowchart LR
    be["backendのタスク<br/>2〜6個"]
    metric["CloudWatch<br/>CPU使用率の平均<br/>1分ごと"]
    high{"70%超が<br/>2分続いた?"}
    low{"30%未満が<br/>5分続いた?"}
    addOne["1つ増やす<br/>次の増加まで60秒待つ<br/>上限は6"]
    removeOne["1つ減らす<br/>次の削減まで300秒待つ<br/>下限は2"]

    be --> metric
    metric --> high
    metric --> low
    high -->|"はい"| addOne
    low -->|"はい"| removeOne
    addOne --> be
    removeOne --> be
```

アラームが「アラーム状態」の間、増減の処理は1分ごとに呼ばれ続ける。そのため、負荷が高いままなら1つずつ増え続け、上限の6で止まる。ただし、1つ増やしたあとの60秒(減らしたあとは300秒)は、次の増減をしない。Step 10のテストでは、増える間隔は2分、減る間隔は6分だった。

負荷がかかったときの動きの例(間隔は、テストで記録された値に合わせた):

| 経過 | CPU使用率の平均 | 起きること | タスク数 |
|---|---|---|---|
| 負荷がかかる前 | 10% | 下限の2なので、減らない | 2 |
| 70%を超えて2分 | 85% | 70%超が2分続いたので、1つ増やす | 3 |
| さらに2分 | 78% | まだ70%を超えていて、待ち時間(60秒)も過ぎたので、もう1つ増やす | 4 |
| さらに1分 | 55% | 70%以下になったので、増えなくなる | 4 |
| 負荷が止まって約7分 | 10% | 30%未満が5分続いたので、1つ減らす(データが届くまでの遅れを含む) | 3 |
| さらに6分 | 10% | 待ち時間(300秒)が過ぎたので、もう1つ減らす | 2 |

方式には、ステップスケーリングを使った。増やす基準(70%)と減らす基準(30%)を、別々に決められるためである。ターゲット追跡スケーリングでは、目標値を1つ決めると、減らす基準は目標値の少し下に自動で決まる。そのため、30%を指定できない。

### 増えたタスクはどこに置かれるか

**置ける場所の候補は、サービスに指定したサブネットである**。今回は、タスク用のプライベートサブネット2つ(ap-northeast-1a と 1c)。ECSがこの外にタスクを置くことはない。AZを増やしたいときは、サブネットを足す。

**候補の中でどこに置くかは、ECSが決める**。Fargateは、AZごとのタスク数ができるだけ均等になるように置く。Fargateでは置き方(配置戦略)を指定できない(EC2で動かす場合は指定できる)。

| backendのタスク数 | AZごとの数 |
|---|---|
| 2(最小) | 1と1 |
| 3 | 2と1 |
| 4 | 2と2 |
| 5 | 3と2 |
| 6(最大) | 3と3 |

数が多いほうのAZがどちらになるかは、ECSが決める。

- **AZが止まったとき**: ECSは、残ったAZにタスクを寄せて数を保つ。AZが戻ると、AZの再配置(テンプレートで有効にした `AvailabilityZoneRebalancing`)が働く。タスクの少ないAZで新しいタスクを起動し、それが正常になってから、多いAZのタスクを止めて均等に戻す
- **数が偏っても、負荷は偏らない**: ALBは、AZをまたいで全タスクに均等に振り分ける(クロスゾーン負荷分散。ALBでは既定で有効)。3つのタスクが2対1に分かれていても、1つあたりの負荷は同じになる
- **外への通信**: 増えたタスクは、置かれたAZのNAT Gatewayを使う

## 6. セキュリティ

### 誰が誰に接続できるか(セキュリティグループ)

```mermaid
flowchart LR
    pl["CloudFront<br/>プレフィックスリスト"]
    sgAlb["ALBのSG<br/>80番を受ける"]
    sgFe["frontendのSG<br/>3000番を受ける"]
    sgBe["backendのSG<br/>8080番を受ける"]
    sgDb["RDSのSG<br/>5432番を受ける"]

    pl --> sgAlb
    sgAlb --> sgFe
    sgAlb --> sgBe
    sgBe --> sgDb
    sgFe -.->|"届かない"| sgDb

    linkStyle 4 stroke:#d33,stroke-width:2px
```

各層は、直前の層からの通信だけを受け付ける。frontendは、RDSにもbackendにも接続できない。Step 9のComposeで、frontendをback-tierのネットワークに入れなかったのと同じ考え方である。

さらに、タスクはプライベートサブネットに置き、パブリックIPを持たせない。セキュリティグループの設定を誤っても、インターネットから直接は届かない。守りを、セキュリティグループとネットワークの配置の二重にしている。

### 秘密情報の渡し方

```mermaid
flowchart LR
    ssm[("Parameter Store<br/>暗号化して保管")]
    ecs["ECS<br/>タスク実行ロールの権限で読む"]
    ctr["backendのコンテナ<br/>環境変数として受け取る"]
    ssm --> ecs --> ctr
```

パスワードやAPIキーは、テンプレートにもイメージにも書かない。DBのパスワードは接続URLに入れず、環境変数 `PGPASSWORD` で渡す。GoのDBドライバ(pgx)は、URLにパスワードが無いとき、この環境変数を使う。

## 7. テンプレートの中身

`personal-calendar-ecs.yaml` は、次のまとまりでできている。

| まとまり | 主なリソース | Step 8との違い |
|---|---|---|
| ネットワーク | VPC、サブネット8つ(パブリック・ALB用・タスク用・DB用をAZごとに)、Internet Gateway、NAT Gateway 2つ、ルートテーブル | タスク用のプライベートサブネットとNAT Gatewayを足した。パブリックサブネットには、NAT Gatewayだけを置く |
| セキュリティグループ | ALB・frontend・backend・RDSの4つ | EC2用の1つを、frontend用とbackend用に分けた |
| データベース | RDS PostgreSQL(マルチAZ) | 同じ |
| ロードバランサ | 内部向けALB、ターゲットグループ2つ、振り分けのルール | ターゲットグループを2つにし、パスで振り分ける |
| CloudFront | VPCオリジン、ディストリビューション | 同じ |
| 権限・ログ | タスク実行ロール、ロググループ | EC2のインスタンスロールの代わり |
| ECS | クラスター、タスク定義2つ、サービス2つ | EC2とAuto Scalingグループの代わり |
| オートスケーリング | スケーリングの対象、ポリシー2つ、アラーム2つ | 新しく追加 |

backendのオートスケーリングに関わるリソースは、次のようにつながっている(矢印は「参照している」の向き)。

```mermaid
flowchart LR
    alarmHi["BackendCpuHighAlarm<br/>70%超が2分"]
    alarmLo["BackendCpuLowAlarm<br/>30%未満が5分"]
    polOut["BackendScaleOutPolicy<br/>1つ増やす"]
    polIn["BackendScaleInPolicy<br/>1つ減らす"]
    target["BackendScalableTarget<br/>最小2・最大6"]
    svc["BackendService<br/>タスク数を保つ"]
    td["BackendTaskDefinition<br/>イメージ・CPU・メモリ・秘密情報"]
    tg["BackendTargetGroup<br/>ヘルスチェック /api/health"]
    rule["BackendListenerRule<br/>/api/* などを送る"]

    alarmHi --> polOut --> target
    alarmLo --> polIn --> target
    target --> svc
    svc --> td
    svc --> tg
    rule --> tg
```

## 8. Step 9(Compose)との対応

| Step 9(Docker Compose) | Step 10(ECS) |
|---|---|
| `docker-compose.yml` | CloudFormationのテンプレート |
| サービス(frontend・backend・db) | ECSのサービス(frontend・backend)と、RDS |
| `build:` でその場でビルド | Macでビルドし、ECRにpushする。ECSはビルドせず、イメージを取得するだけ |
| `healthcheck:` | タスク定義のヘルスチェックと、ALBのヘルスチェック |
| `depends_on:`(起動の順番) | 順番の指定はない。それぞれ独立に起動し、正常になったものにALBが振り分ける |
| `networks:`(front-tier・back-tier) | セキュリティグループ |
| `ports: 127.0.0.1:3000` | CloudFront → 内部向けALB |
| `.env` と `environment:` | Parameter Storeと、タスク定義の `secrets` |
| `volumes: db-data` | RDS(マルチAZ) |
| 各サービス1つ | frontendは1つ、backendはCPU使用率に応じて2〜6個。サービスごとに数を決められる |

## 9. 設計で選んだこと

| 判断 | 選んだもの | 理由 |
|---|---|---|
| frontendとbackend | 別々のECSサービス | backendだけを増減できる。ALBが `/api/*` をGoへ直接送るので、Next.jsは画面だけを返し、負荷が増えにくい |
| frontendの数 | 1つ(固定) | 本来は可用性の観点から2つが望ましいが、ECSで動かす利点を示すため、1つにした(下の「frontendを1つにした理由」) |
| 実行環境 | ECS on Fargate | サーバー(EC2)のOSを管理しなくてよい |
| CPUの種類 | ARM64 | Mac(Apple Silicon)でビルドしたイメージが、そのまま動く。x86より料金も安い |
| タスクを置く場所 | プライベートサブネット(パブリックIPなし) | 以前のメンタリングで「本番環境ではパブリックサブネットには置かない」とフィードバックを受けたため(下の「タスクをプライベートサブネットに移した理由」) |
| 外への通信 | NAT Gateway(AZごとに1つ) | 天気APIなどを呼ぶため。片方のAZが止まっても、もう片方のAZのタスクが外と通信でき、新しいタスクも起動できるよう、AZごとに置いた |
| スケーリングの方式 | ステップスケーリング | 増やす基準と減らす基準を、別々に決められる |
| DBのパスワード | 環境変数 `PGPASSWORD` で渡す | 接続URLに秘密を入れずに済み、Goのコードも変えなくてよい |
| イメージのタグ | コミットのハッシュ。上書きは禁止 | どのコードが動いているかを特定できる |
| HTTPS | CloudFront(Step 8と同じ) | 独自ドメインがなくてもHTTPSにできる |

### frontendを1つにした理由

**本来は、AZごとに1つ(計2つ)置くのが望ましい**。2つあれば、片方のタスクやAZが止まっても、もう片方が画面を返し続ける。1つだと、ECSが代わりのタスクを起動するまでの間(1〜2分の見込み)、画面を新しく開いたり、再読み込みしたりできない。

それでも1つにしたのは、ECSで動かす利点を、Step 8のEC2と比べて示すためである。

| 比べること | ECS(Step 10) | EC2(Step 8) |
|---|---|---|
| 数の決め方 | サービスごとに決められる。画面は1つで固定し、APIだけを2〜6の間で増減する | 1台の中でNext.jsとGoを両方動かしていたため、片方だけを増やすことはできない |
| 落ちたときの入れ替え | ECSが代わりのタスクを起動する。ビルド済みのイメージを起動するだけなので、1〜2分で戻る見込み | Auto Scalingが代わりのEC2を起動する。起動のたびにGitHubからコードを取得してビルドするため、10分前後かかる |

なお、コードの更新では、新しいタスクが正常になってから古いタスクを止める。そのため、1つでも更新で画面が途切れることはない。

**影響は限られる**。frontendが止まっている間も、すでに開いている画面はそのまま使える。画面のプログラムはブラウザで動いており、データはALBからbackendへ直接届くAPIで取るためである。このアプリはダッシュボードを開いたまま使うことが多く、画面の移動がほとんど無い。そのため、影響を受けるのは、その間に画面を開き直す人に限られる。

| frontendが止まっている間の操作 | どうなるか |
|---|---|
| 開いている画面で、ToDoを追加する・天気を見る | 使える(APIを呼ぶだけ) |
| curlでAPIを呼ぶ(課題の動作確認) | 影響なし |
| 再読み込みする・新しく開く | エラーになる。CloudFrontもService Worker(通知用)も画面をキャッシュしていないため、代わりに返せるものが無い |
| ログイン・ログアウト(セッション切れを含む)で画面を移る | エラーになることがある |

スマートフォンでは、裏に回したブラウザのタブや、ホーム画面に追加したアプリが閉じられ、戻ったときに読み込み直すことがある。その場合は、再読み込みと同じ扱いになる。

APIは、backendが最低2つ、2つのAZに分かれて動くので止まらない。課題の可用性の要件はAPIが対象なので、それも満たしている。

2つにしても防げるのは、タスクが1つ落ちる障害(タスクの異常やAZの障害)だけである。イメージ自体に不具合があれば、2つあっても両方が落ちる。コードの更新で起きた不具合は、1つでも2つでも、サーキットブレーカーが元の版に戻す。つまり1つにした代償は、タスクが落ちたときに、その1〜2分の間に画面を開く人が待たされることである。

戻るまでの実際の時間は、frontendのタスクを止める試験([`infra/ecs/README.md`](../infra/ecs/README.md)の「9. 机上確認」)で測る。

### タスクをプライベートサブネットに移した理由

**以前のメンタリングで「学習なのでよいが、本番環境ではパブリックサブネットには置かない」とフィードバックを受けた**。Step 8では費用を抑えるため、NAT Gatewayを置かず、EC2をパブリックサブネットに置いていた。EC2はパブリックIPを持ち、セキュリティグループでALBからの通信だけを受け付けていた。

Step 10では、このフィードバックをもとに、タスクをプライベートサブネットに移し、外への通信はNAT Gatewayを通す形にした。Step 7の最初の設計もこの形だったが、費用を抑えるために外していた。

| 比べること | パブリックサブネット(Step 8) | プライベートサブネット + NAT Gateway(Step 10) |
|---|---|---|
| インターネットからの届きやすさ | パブリックIPを持つ。守りはセキュリティグループだけ | パブリックIPを持たない。セキュリティグループの設定を誤っても、直接は届かない |
| 外へ出るときの送信元IP | サーバーごとに違い、入れ替えると変わる | NAT GatewayのIPに固定される。外部サービスから接続元IPの登録を求められても対応できる |
| 費用 | NAT Gatewayの費用がかからない | NAT Gatewayは1つ1時間あたり約$0.062。2つ置くと、全体で1時間あたり約$0.12増える(タスクのパブリックIPの料金がかからなくなる分を差し引いた概算) |

**NAT GatewayはAZごとに置いた(計2つ)**。NAT GatewayはAZの中では冗長化されているが、AZごと止まると使えない。1つだけだと、そのAZが止まったとき、もう片方のAZのタスクは外部APIを呼べず、新しいタスクも起動できない(ECRからイメージを取得できず、Parameter Storeの秘密情報も読めない)。

特に今回はfrontendを1つにしている。NAT Gatewayが1つで、frontendと同じAZにあり、そのAZが止まると、ECSが別のAZで代わりを起動しようとしても、イメージを取得できず画面が戻らない。AZごとに置けば、AZの障害のときも「落ちたタスクをECSが自動で入れ替える」が成り立つ。Step 7の最初の設計でも、同じ理由でAZごとに置く案を採っていた。

**別の方法**: AWSのサービス(ECR・CloudWatch Logs・Parameter Store)への通信だけなら、NAT Gatewayの代わりにVPCエンドポイントでも届く。今回は天気APIなどインターネット上のサービスを呼ぶため、NAT Gatewayが必要になる。

## 10. 構築当日の流れ

AWSの操作はCloudShell(AWSコンソールの中のターミナル)で行い、イメージのビルドと動作確認はMacで行う。

```mermaid
sequenceDiagram
    autonumber
    participant M as Mac
    participant CS as CloudShell
    participant AWS

    CS->>CS: コードを取得し、使う値を用意する
    CS->>AWS: ECRのスタックを作る
    CS->>M: ECRのログイン用パスワード (ファイル)
    M->>AWS: イメージをビルドして、ECRにpush
    CS->>AWS: 本体のスタックを作る (40〜60分、ここから課金)
    M->>AWS: curlとブラウザで動作確認
    M->>AWS: コンソールでスクリーンショットを撮る
    CS->>AWS: 本体のスタックを削除する
```

費用は、本体のスタックがある間、1時間あたり約$0.25(東京リージョンでの概算。そのうちNAT Gateway 2つが約$0.12)。作成から削除までを3時間で終えれば、約$0.75である。

## 11. 提出物

### 要件と、それを示すもの

| 要件 | どう満たすか | 示すもの |
|---|---|---|
| イメージをレジストリに置く | ECR(タグはコミットのハッシュ) | ECRのイメージ一覧 |
| コンテナで動かし、インターネットから使える | ECS on Fargate、CloudFront経由で公開 | curlの結果 |
| ALBで振り分け、異常なコンテナを切り離す | ターゲットグループのヘルスチェック | ターゲットとヘルスチェックの設定画面 |
| 一部が壊れても応答が続く | 2つのAZに分けて置き、ECSが入れ替える | タスク一覧の画面(できれば、タスクを止める試験も) |
| 2〜6個で自動で増減する(70%超で増やし、30%未満で減らす) | ステップスケーリングとアラーム2つ | オートスケーリングとアラームの設定画面 |
| Step 8のRDSを使う | Step 8と同じ定義のRDS(マルチAZ) | 構成図と概要 |
| frontendも動かす(任意) | 別のサービスで1個に固定(本来は2個が望ましい) | ブラウザの画面 |

### チェックリスト

**概要**
- [ ] 構成の特徴(Step 9からの変化)
- [ ] 使ったサービスの一覧

**インフラ構成図**
- [ ] draw.ioで作り、PNGに書き出す(Step 8の図をもとにする)

**動作確認**(Macのcurl)
- [ ] 疎通: `GET /api/health`
- [ ] 書き込み: `POST /api/tasks`(先に `POST /api/login` でログインする)
- [ ] 読み取り: `GET /api/tasks`
- [ ] ブラウザ: ログイン画面、ダッシュボード、ToDoを追加した状態

**机上確認**(スクリーンショットと説明)
- [ ] 可用性: backendのタスク(2つのAZ)、ターゲット(Healthy)、ヘルスチェックの設定、デプロイの設定
- [ ] (任意)backendのタスクを1つ止めても、応答が続くこと
- [ ] (任意)frontendのタスクを止めると、画面が一時的に出なくなり、ECSが代わりを起動して戻ること
- [ ] スケーリング: 最小2・最大6とポリシー2つ、CloudWatchのアラーム2つ
- [ ] (任意)ネットワーク: NAT Gatewayが2つのAZにあること、タスク用のルートテーブルの `0.0.0.0/0` が同じAZのNAT Gatewayを向いていること、タスクにパブリックIPが無いこと
- [ ] それぞれ、なぜ基準を満たすかの説明

**まとめ**
- [ ] 苦労したこと、工夫したこと、学んだこと

**片付け**
- [ ] 本体のスタックを削除し、`DELETE_COMPLETE` になったことを確かめる
