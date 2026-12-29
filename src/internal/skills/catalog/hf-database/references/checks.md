# 仓储、分页与连接池的验证

在目标版本运行 `go doc github.com/hyperf/hf/src/database.Cursor`，先对照排序值、主键与数据库列类型。

## 场景一 · 同名商品翻页

- 前置 隔离库含标题 A、A、B 及唯一主键，排序列非空。
- 操作 按 title 排序，`repo.CursorPage(ctx, db, q, nil, false, 2)` 后以末行标题与主键构造 `database.Cursor` 取下一页，从首行反向翻回。
- 预期 同名项按键稳定排序，空页不越界。不混用 Join 和 Page，另列各驱动实测结果。
- 失败与清理 核对过滤条件和排序是否变动，删除测试数据。

## 场景二 · 连接预算耗尽

- 前置 专属测试池最大连接一条，持有该连接。
- 操作 用短期限 `context.WithTimeout` 从池执行查询，再释放占用重试读取。
- 预期 首次等待可取消，`WaitCount` 增长，释放后读取可用。
- 失败与清理 若超时不生效，检查驱动、上下文和连接归还，关闭专属池。

### MySQL 组件补充检查

- 用两个健康的隔离副本设置 `ReadAddrs="round_robin(a:3306|b:3306)"`、`MaxOpen=1`、`MaxIdle=0`。在新读池串行执行三次 `SELECT @@server_uuid` 并分别读取结果，预期依次命中 A、B、A。改用 `ReadAddrs="a:3306|b:3306"` 重建池，预期均命中 A。先关闭读池再关闭写池。
- 在独立进程中让回环端点接受连接后保持静默，设置短读取超时和更长的调用期限。分别检查组件读写池的 `PingContext` 返回错误匹配 `ErrConnect`，stderr 无端点信息，最后关闭连接池和监听器。

## PHP 对照边界

- 部分迁移 · `hyperf/database`、`hyperf/db`、`hyperf/db-connection`、`hyperf/database-sqlite`、`hyperf/database-pgsql`、`hyperf/database-sqlserver`、`hyperf/paginator`
- Go 原生替代 · `hyperf/pool`
