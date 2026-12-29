# 数据库迁移

[开发者手册](../README.md) · [数据库与查询](database.md) · [ORM 模型](orm.md) · [缓存](cache.md)

将结构变更写成有序的 `database.Migration` 列表。部署工具或独立的应用命令负责执行。升级时传入完整列表，框架核对已执行的版本和 SQL 摘要后，只应用剩余版本。

## 生成建表文件

本页接续[商品应用](database.md)的 MySQL 示例。确认 `config/local.json` 指向空的开发库，在 `inventory` 项目根目录运行以下命令。

~~~bash
hf make migration 1 products id:uint64,category_id:uint64,title:string,deleted_at:nulltime
~~~

命令生成 `migrations/v1.go` 中的 `V1()`，不会连接数据库。第一列是主键，支持 `int64`、`uint64` 或 `string`。后续还可使用 `bool`、`time`、`nulltime`、`bytes`。生成的建表语句使用 MySQL InnoDB 和 utf8mb4。版本须为递增正整数，已有文件会保留。

**首次执行前先检查回退 SQL。** 生成的 `Down` 会删除整张表。下面的示例在组装计划时明确将其清空，避免自动删除商品数据。已经上线的版本不能再改动任一方向的 SQL。

## 从 MySQL 现有表生成迁移

在独立应用中设置只读的 `HF_MYSQL_DSN`，用 `hf make migration --from-db 27 products` 生成 `migrations/v27.go`。临时探测程序需要 Go 和 MySQL 驱动缓存。命令只读取表定义并编译生成的文件，不执行迁移。已有同名文件或版本倒退会被拒绝。

适用于由可信团队维护的 InnoDB 基表。保留 SHOW CREATE TABLE 返回的列、默认值及索引，移除当前自增计数。视图、分区、自定义存储选项以及包含分号或特殊注释的定义可能被拒绝。检查列注释、默认值、外键依赖和回退语句，避免将敏感信息写入源码。先在空库复核，不要把建表迁移直接应用到已有同名表的库。

## 注册迁移命令

**使用 `database.MigrationCommand` 的项目需同步升级运行时的 `database` 包。** 旧版数据库包无法识别 `migrate status` 和 `migrate rollback`，即使应用分发成功，也会报 `database: unknown migration command`。请先按[升级说明](../quick-start/install.md#升级和回退)更新框架依赖或随附运行时。仅更新 `hf` 工具不会替换数据库包。

迁移已有命令时，同步修改 `//hyperf:command`、帮助注释、启动脚本和传给 `db.MigrationCommand` 的命令名。命令行按词传入，函数参数仍是一个完整字符串，例如 `"migrate status"`。保留原历史表名和迁移计划。

在 `modules/app/schema.go` 中加入以下代码。应用显式绑定连接池、数据库方言、历史表和完整计划。版本 1 建表，版本 2 添加分类索引。根据需要选择三个命令，若不允许命令行回退，可省略 `RollbackProducts` 和它的声明。没有注册的项目不会出现这些命令。

~~~go
package app

import (
    "context"
    "database/sql"
    "time"

    "example.com/inventory/migrations"
    "github.com/hyperf/hf/src/database"
)

func productPlan() []database.Migration {
    initial := migrations.V1()
    initial.Down = ""
    return []database.Migration{
        initial,
        {
            Version: 2,
            Up: "CREATE INDEX products_category_idx ON products (category_id)",
            Down: "DROP INDEX products_category_idx ON products",
        },
    }
}

func productMigration(ctx context.Context, pool *sql.DB, name string, args []string) (string, error) {
    db, err := database.New(pool)
    if err != nil {
        return "", err
    }
    ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
    defer cancel()
    return db.MigrationCommand(ctx, database.MySQL, "products_history", productPlan(), name, args)
}

//hyperf:command migrate status
//hf:summary Show applied and pending product migrations without writing.
//hf:usage migrate status
func ProductMigrationStatus(ctx context.Context, args []string, pool *sql.DB) (string, error) {
    return productMigration(ctx, pool, "migrate status", args)
}

//hyperf:command migrate
//hf:summary Apply all pending product migrations.
//hf:usage migrate --confirm
func MigrateProducts(ctx context.Context, args []string, pool *sql.DB) (string, error) {
    return productMigration(ctx, pool, "migrate", args)
}

//hyperf:command migrate rollback
//hf:summary Revert only the most recently applied product migration.
//hf:usage migrate rollback --confirm
func RollbackProducts(ctx context.Context, args []string, pool *sql.DB) (string, error) {
    return productMigration(ctx, pool, "migrate rollback", args)
}
~~~

在项目根目录执行下列命令。若已有 `dist/`，构建前先移走并保留原产物。

~~~bash
hf generate .
hf build .
./dist/app migrate status --help
./dist/app migrate status
~~~

帮助无需连接数据库。实际查询只读取历史表及其可见性，不建表，也不申请迁移写锁。首次使用空库时，历史表尚不存在，查询返回非零，提示 `migration history table not found or not visible`。若已有部署，请先核对数据库、表名和权限。连接或查询失败、历史脏标记和摘要不符也会返回非零，均不能按未执行处理。

确认指向用于演示的空库后，显式执行升级。所有环境的写操作都需要唯一参数 `--confirm`。它只代表操作确认，数据库用户仍须有相应权限。

~~~bash
./dist/app migrate --confirm
./dist/app migrate status
~~~

首次升级会创建历史表、商品表和索引。成功时输出 `migrate complete`，状态查询依次显示 `1 applied` 和 `2 applied`。原计划再运行时跳过已完成的步骤。状态只反映查询时刻的历史记录。后续增加版本 3 时保留前两项，只在 `productPlan` 末尾追加。与手写版本并用时，自行确保生成文件的版本号也不重复。

## 单步回退与错误恢复

回退前先核对目标数据库、备份和依赖该结构的应用版本。仅在演示库中试验以下命令。

~~~bash
./dist/app migrate rollback --confirm
./dist/app migrate status
~~~

首次回退后显示 `1 applied` 和 `2 pending`。重新执行 `./dist/app migrate --confirm` 可恢复索引。遇到超时、断连或提交结果不确定时，先核实数据库状态，避免直接重试回退导致误撤上一版本。

回退命令使用同一历史表和**完整原计划**调用 `db.Rollback(ctx, "products_history", productPlan())`。每次只撤销最后一条。此例第一次回退仅删除索引，第二次会返回 `database.ErrIrreversible`，商品表仍保留。历史为空时回退无操作。

可以用 `errors.Is` 识别以下错误。

| 错误 | 含义与处理 |
| --- | --- |
| `database.ErrMigrationBusy` | 迁移锁被占用。检查并行部署任务，确认先前任务完成后再运行 |
| `database.ErrDrift` | 历史版本或摘要与计划不符。恢复原始 SQL，通过新版本修正结构。只改空格也可能改变摘要 |
| `database.ErrDirty` | 发现未完成标记。暂停部署，对照实际表结构、备份和执行日志判断 DDL 是否已生效 |
| `database.ErrIrreversible` | 版本未提供回退语句。需要另行规划恢复或向前修复 |

历史表只能核对已保存的记录。人为删掉末尾记录、手动改表或数据库连接在提交时中断，都需要另外核查真实结果。不要直接清空历史或反复执行不确定是否成功的 DDL。

## 方言和事务边界

| 方言 | 执行方式 | 失败边界 |
| --- | --- | --- |
| MySQL | `Migrate`、`Rollback` 或传 `database.MySQL`。使用会话命名锁，要求自动提交 | DDL 可能隐式提交。执行前写入 `up` 或 `down` 标记，中断后需要核对真实状态 |
| PostgreSQL | `MigrateFor`、`RollbackFor` 配合 `database.PostgreSQL` 和事务级咨询锁 | 一次升级中的所有待执行版本和历史写入共用事务 |
| SQLite | `MigrateFor`、`RollbackFor` 配合 `database.SQLite`，在核对历史前取得写锁 | 一次升级共用事务，可能与其他写操作争用锁 |
| SQL Server | 当前没有迁移执行器 | 使用应用自己的结构部署流程 |

例如为 PostgreSQL 调用 `db.MigrateFor(ctx, database.PostgreSQL, "products_history", plan)` 时，应单独编写该方言的 `plan`。生成器的 MySQL 语句含无符号类型和引擎选项，不能直接复用。

每个方向只使用一条可信的 DDL。PostgreSQL 和 SQLite 的执行器接受建表、改表、删表以及创建或删除索引，拒绝多语句与显式事务控制。MySQL 连接请关闭多语句选项。生产环境建议为部署命令使用独立连接与权限，避免让普通请求执行 DDL。
