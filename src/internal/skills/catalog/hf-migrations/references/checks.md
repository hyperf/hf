# 规划可审查的数据库变更的验证

在目标版本运行 `go doc github.com/hyperf/hf/src/database.MigrationCommand`，确认当前驱动、历史表与可用子命令。

## 场景一 · 空库往返

- 前置 授权的临时空库，版本一建表无 Down，版本二增索引且可回退。
- 操作 先查 `./dist/app migrate status`。全新空库缺历史表会非零退出，独立核实确实是空库且权限正确后才核准 SQL，执行 `./dist/app migrate --confirm`，再 `./dist/app migrate rollback --confirm` 一次并查询状态。
- 预期 只撤最新索引，表仍在，1 applied、2 pending。
- 失败与清理 断连先查实际结构和历史，不盲目再退，释放临时库。

## 场景二 · 历史漂移

- 前置 已应用版本一的隔离副本。
- 操作 在测试计划中改变已应用的 SQL 空格，再用 `./dist/app migrate status` 对照历史并尝试受控升级。
- 预期 历史校验报 `database.ErrDrift`，不执行新增版本。遇到 `ErrDirty` 先核对 DDL 和备份。
- 失败与清理 恢复原计划并复查，生产修正只能追加版本，禁止抹历史。

## PHP 对照边界

- 部分迁移 · `hyperf/migration-generator`
