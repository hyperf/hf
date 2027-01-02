# HF

[简体中文](README.md) | 繁體中文 | [English](README.en.md)

HF 是一套 Go 應用程式框架，元件設計參考了 [Hyperf](https://github.com/hyperf/hyperf)，適合用來開發 Web 服務、微服務和背景工作。你可以先寫一個 HTTP 端點，再依需求加入資料庫、快取、訊息佇列和排程工作。

HF 透過 Go 型別和明確的宣告管理相依關係。`hf` 命令列工具會產生組裝元件的程式碼，讓 HTTP、JSON-RPC、命令列和佇列工作共用同一套業務邏輯。應用程式可以獨立編譯和執行，無需安裝 PHP 或 Swoole。透過 Hyperf 的 `multiplex.default` 通訊協定，你可以[從 PHP 呼叫 Go 服務](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#php-hyperf-调用-go-服务)，也可以[從 Go 呼叫 PHP 服務](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#go-调用-php-hyperf-服务)。

## 快速安裝 `hf`

請先確認已安裝 Go 1.26.0 或更新版本，再執行下列指令，從主分支安裝命令列工具並確認版本。

~~~sh
go install github.com/hyperf/hf/cmd/hf@main
hf version
~~~

如果終端機找不到 `hf`，請將 `go env GOBIN` 顯示的目錄加入 `PATH`。若輸出為空，請改用 `$(go env GOPATH)/bin`。若 Go 模組代理伺服器尚未同步，可[直接從 GitHub 安裝](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#直接从-github-安装)。

如果舊專案仍匯入 `github.com/hyperf/hf/src/...`，請先閱讀[套件路徑遷移與還原指南](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#从-src-布局迁移)。若更新時收到舊版執行檔備份的提示，請先[確認並另存 `.hf.previous`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#另存旧入口的备份)，再重新執行更新。

安裝後，執行 `hf update --check` 檢查是否有新版本，再用 `hf update` 更新命令列工具。如果懷疑代理伺服器的快取尚未更新，且網路環境允許直接連線，可用 `hf update --check --channel main --direct` 確認主分支的最新版本。

如需重新安裝相同版本，請使用 `hf update --force` 或 `hf update -f`。工具只保留一份備份，每次成功更新或重新安裝都會覆寫上一次的備份。你可以先用工具的副本練習[升級至指定的提交版本並離線還原](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md#按提交升级工具并离线回退)。更新工具不會變更現有的應用程式或已安裝的 Skills。

## 快速建立專案

請在 HF 原始碼目錄之外執行下列指令。這個範例使用最精簡的專案範本，不需要資料庫或 Redis。`demo` 是新建的專案目錄，`example.org/demo` 是應用程式的 Go 模組路徑。

~~~sh
hf new --preset minimal demo example.org/demo
cd demo
hf doctor .
hf list --app
go test ./...
hf build .
./dist/app list
./dist/app version
./dist/app serve 127.0.0.1:9501
~~~

新專案可[按需選擇元件](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#选择应用骨架)。用 `hf new --with queue-core,schedule-local worker` 建立含任務登錄表與本機排程的應用程式，無需啟動 Redis。只用 Redis 快取時選 `cache-store`，需要 Redis Streams 時選 `queue-redis`。

`hf list` 會列出工具本身的指令，`hf list --app` 則會從原始碼列出應用程式的指令。建置前，可在專案的子目錄中執行 [`hf help --app app info`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) 查看用法。部署後，可用 [`./dist/app list` 和 `./dist/app version`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#部署环境的只读查询) 確認指令和版本。

看到 `LISTEN 127.0.0.1:9501` 後，請開啟另一個終端機，執行下列指令測試服務。

~~~sh
curl -fsS http://127.0.0.1:9501/
~~~

預設首頁會回傳以下 JSON。

~~~json
{"method":"GET","message":"Hi, HF."}
~~~

向 `/healthz` 發送請求可檢查程式是否正常執行，預期會收到 `ok`。在第一個終端機按下 `Ctrl+C` 即可停止服務。接著可參考[快速入門](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md)，為應用程式新增 API 端點。

重新建置時，可用 [`hf build --force`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#覆盖构建) 覆寫通過驗證的舊版建置產物。如需保留舊版本，請先將 `dist/` 移到其他位置。

需要自訂 Go 套件名稱時，可用 [`hf make service --pkg billingapi billing`](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#单独指定生成包名) 保留原服務名稱。[模型快取](https://github.com/hyperf/hf-docs/blob/main/api/go/cache.md#modelcache) 使用頂層套件 `modelcache`，可直接載入 SQL 查詢結果。主線的模型投影、HTTP 工作階段與設定組裝分別移到 `elasticsearch/projection`、`web/session` 和 `config/provider`。請一併更新 CLI 和執行環境，重新產生組裝程式碼。升級前請核對[套件名稱遷移表](https://github.com/hyperf/hf-docs/blob/main/api/go/README.md#迁移已更名的包)。

## AI 程式設計助手

[hf-assistant](skills/hf-assistant/SKILL.md) 會依照專案慣例，協助你開發、除錯及測試 HF 應用程式，提供 [48 個主題和 5 個離線範例](skills/hf-assistant/references/)。例如，你可以在 Codex 中輸入 `$hf-assistant 請參考現有的訂單模組，實作退款 API，並補上交易回滾測試`。

執行 `hf skills install` 即可安裝到目前的專案。若要讓所有專案都能使用，請加上 `-g`。執行 `hf skills` 可查看版本。自 Skills 1.2.0 起，僅提供新的入口。若已安裝 `hf-framework`，請先閱讀[升級與還原說明](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#升级与回退)。

團隊也可以[使用 npx 安裝](https://github.com/hyperf/hf-docs/blob/main/quick-start/skills.md#使用-npx-安装)。同一個目錄請只用一種工具管理。

~~~sh
npx skills add hyperf/hf --skill hf-assistant
~~~

## 版本與遷移

若舊專案使用冒號分隔應用程式的指令名稱，請先依照[多詞指令升級說明](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#多词命令与旧项目升级)更新宣告和啟動指令碼。

目前的 Go 模組路徑為 `github.com/hyperf/hf`。本文的主線範例不適用於 `v0.1.0-beta.1` 候選版本。如需固定版本或升級現有應用程式，請參閱[安裝與遷移說明](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md)、[版本發布頁面](https://github.com/hyperf/hf/releases)和[變更紀錄](CHANGELOG.md)。

## 開發文件

下列連結指向簡體中文版的 HF 開發手冊。

| 主題 | 相關章節 |
| --- | --- |
| 快速上手 | [開發手冊](https://github.com/hyperf/hf-docs/blob/main/README.md) · [Go API 參考手冊](https://github.com/hyperf/hf-docs/tree/main/api/go) · [安裝](https://github.com/hyperf/hf-docs/blob/main/quick-start/install.md) · [快速入門](https://github.com/hyperf/hf-docs/blob/main/quick-start/overview.md) · [目錄結構](https://github.com/hyperf/hf-docs/blob/main/quick-start/structure.md) |
| 命令列 | [指令速查](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md) · [工具使用說明](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#查询工具命令) · [應用程式指令](https://github.com/hyperf/hf-docs/blob/main/quick-start/cli.md#从源码查询应用命令) · [產生程式碼](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md) · [產生 PATCH 請求](https://github.com/hyperf/hf-docs/blob/main/quick-start/generators.md#生成-patch-请求) |
| 核心元件 | [設定](https://github.com/hyperf/hf-docs/blob/main/core/config.md) · [動態設定](https://github.com/hyperf/hf-docs/blob/main/core/config.md#动态更新业务配置) · [相依性注入](https://github.com/hyperf/hf-docs/blob/main/core/di.md) · [編譯期 AOP](https://github.com/hyperf/hf-docs/blob/main/core/aop.md) · [跨套件規則與入口限制](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#102-确定切面的目标模块) · [切面單元測試 (`aop/aoptest`)](https://github.com/hyperf/hf-docs/blob/main/api/go/aop.md#aopaoptest) · [產生切面包裝](https://github.com/hyperf/hf-docs/blob/main/core/aspect.md) · [檢查切面與包裝檔案](https://github.com/hyperf/hf-docs/blob/main/core/aop.md#142-hf-aop-check-静态检查与-json-输出) · [上下文](https://github.com/hyperf/hf-docs/blob/main/core/context.md) · [事件](https://github.com/hyperf/hf-docs/blob/main/core/events.md) · [生命週期](https://github.com/hyperf/hf-docs/blob/main/core/lifecycle.md) · [帳期走訪、日期差與工作日](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbon) · [可為 NULL 的 SQL 時間](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carboncarbonsql) · [相對時間與在地化日期](https://github.com/hyperf/hf-docs/blob/main/api/go/utilities.md#carbonlocale) |
| HTTP 服務 | [路由](https://github.com/hyperf/hf-docs/blob/main/web/routing.md) · [請求](https://github.com/hyperf/hf-docs/blob/main/web/request.md) · [以 PATCH 更新部分欄位](https://github.com/hyperf/hf-docs/blob/main/web/request.md#用-patch-区分省略和零值) · [回應](https://github.com/hyperf/hf-docs/blob/main/web/response.md) · [中介軟體](https://github.com/hyperf/hf-docs/blob/main/web/middleware.md) |
| 資料存取 | [資料庫](https://github.com/hyperf/hf-docs/blob/main/data/database.md) · [依主鍵分批處理](https://github.com/hyperf/hf-docs/blob/main/data/database.md#按主键分批处理) · [依條件更新部分欄位](https://github.com/hyperf/hf-docs/blob/main/data/database.md#带条件的局部更新) · [資料庫遷移](https://github.com/hyperf/hf-docs/blob/main/data/migrations.md) · [ORM](https://github.com/hyperf/hf-docs/blob/main/data/orm.md) · [關聯統計](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#按分类统计商品) · [快取](https://github.com/hyperf/hf-docs/blob/main/data/cache.md) · [行程內的 LRU 快取](https://github.com/hyperf/hf-docs/blob/main/data/cache.md#进程内-lru-缓存) |
| 工作與微服務 | [非同步佇列](https://github.com/hyperf/hf-docs/blob/main/services/queue.md) · [排程工作](https://github.com/hyperf/hf-docs/blob/main/services/scheduler.md) · [RPC](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md) · [處理 RPC 逾時](https://github.com/hyperf/hf-docs/blob/main/services/governance.md#判断超时后的调用结果) · [應用程式 HTTP 服務停止接收新請求](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#rpc-服务摘流) · [獨立 HTTP 服務停止接收新請求](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#独立-http-服务摘流) · [循序 TCP 服務停止接收新請求](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#顺序-tcp-服务摘流) · [多工服務停止接收新請求](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#多路复用服务摘流) · [服務探索](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md) · [Consul HTTP 就緒檢查](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#consul-http-就绪检查) · [Nacos 輪詢與自動復原](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#nacos-轮询与自动恢复) · [限制舊位址的使用期限](https://github.com/hyperf/hf-docs/blob/main/services/discovery.md#限制旧地址的使用时间) · [等冪 RPC 重試時切換位址](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#幂等-rpc-重试换址) · [重試時優先選擇尚未嘗試的節點](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#重试优先未尝试的节点) · [強型別呼叫切換節點](https://github.com/hyperf/hf-docs/blob/main/services/rpc.md#强类型调用切换节点) |
| 測試與維運 | [執行元件範例](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md#运行组件示例) · [用 `hftest` 驗證 HTTP 與指令](https://github.com/hyperf/hf-docs/blob/main/quick-start/testing.md) · [找出批次作業中失敗的資料列](https://github.com/hyperf/hf-docs/blob/main/data/orm.md#在测试中批量创建商品) · [驗證佇列訊息的發布](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#测试队列发布) · [可觀測性](https://github.com/hyperf/hf-docs/blob/main/services/observability.md) · [部署](https://github.com/hyperf/hf-docs/blob/main/services/deployment.md) |
| 訊息代理 | [透過交易式 Outbox 補發通知](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#用事务-outbox-补发通知) · [專案範本隨附的 RabbitMQ 發布器](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#在应用骨架中加入-rabbitmq) · [發布 RabbitMQ 原始訊息](https://github.com/hyperf/hf-docs/blob/main/services/queue.md#向已有-rabbitmq-交换机发布原始消息) · [Kafka、NATS 與 NSQ](https://github.com/hyperf/hf-docs/blob/main/services/brokers.md) |
