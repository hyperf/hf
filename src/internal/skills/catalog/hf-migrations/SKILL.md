---
name: hf-migrations
description: 仅适用于 Go 框架 HF。从现有表生成可回退迁移。Generate MySQL migrations and rehearse HF migration status and rollback. 只需映射模型选 hf-orm。
---

# 规划可审查的数据库变更

先读项目规则（如 `AGENTS.md`），按 `go.mod` 区分 HF 框架、随附 `framework` 的应用和固定模块应用。查 `hf list --json`，缺项或旧版用 `hf help` 和本地 `go doc` 核实可用范围。普通 Go 或 PHP 项目无 HF 目标时跳过。

1. `hf make migration 1 products id:uint64,title:string` 生成 MySQL 建表定义。已有可信 InnoDB 表用只读 `HF_MYSQL_DSN` 和 `hf make migration --from-db 27 products`。核对索引、注释、默认值与外键。首次应用前在计划中审查 Down，默认删表风险极高。
2. 在应用显式注册 `migrate status`、`migrate` 和允许时的 `migrate rollback`，调用 `db.MigrationCommand`，共用历史表和完整递增计划。只读状态检查不会建历史表。查不到历史要区分新库、错库和权限问题，不能当作全量待执行。MySQL DDL 可能隐式提交。

按需执行[场景与验收](references/checks.md)。保留已有改动，勿手改生成物或输出秘密。仅用合成数据，外部操作、迁移、消费、推送及发布须核对授权。失败时交代最小复现、已排除项、未测边界和清理结果。
