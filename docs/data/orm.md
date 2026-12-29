# ORM 模型与关联

[开发者手册](../README.md) · [查询与事务](database.md) · [数据库迁移](migrations.md) · [缓存](cache.md)

`database.Model[T]` 描述表与列如何映射到 Go 值。`orm.Model[T, K]` 在仓储外提供按主键操作、软删除、事件和变更追踪。`T` 是行类型，`K` 是可比较的主键类型。模型可共享，执行查询时再传入连接池或事务。

## 创建带软删除的模型

先完成[商品应用](database.md)的模型生成和[建表](migrations.md)。示例中的 `models.Product` 包含 `ID`、`CategoryID`、`Title` 和 `DeletedAt` 四个字段。在 `modules/app/product_model.go` 中将 `deleted_at` 配置为软删除列，并增加一个演示命令。

~~~go
package app

import (
    "context"
    "database/sql"
    "fmt"
    "time"

    "example.com/inventory/models"
    "github.com/hyperf/hf/src/data"
    "github.com/hyperf/hf/src/orm"
)

func productModel() (orm.Model[models.Product, uint64], error) {
    repo, err := models.ProductRepository()
    if err != nil {
        return orm.Model[models.Product, uint64]{}, err
    }
    return orm.New(repo, orm.Options[models.Product, uint64]{
        Key: func(p models.Product) uint64 { return p.ID },
        DeletedAt: "deleted_at",
        Deleted: func(p models.Product) bool { return p.DeletedAt.Valid },
        Mark: func(p *models.Product, at *time.Time) {
            p.DeletedAt = sql.NullTime{}
            if at != nil {
                p.DeletedAt = sql.NullTime{Time: *at, Valid: true}
            }
        },
    })
}

//hyperf:command products add
func AddProduct(ctx context.Context, _ []string, db *sql.DB) (string, error) {
    products, err := productModel()
    if err != nil {
        return "", err
    }
    row := models.Product{ID: 42, CategoryID: 7, Title: "茶杯"}
    out := data.Within(ctx, db, func(tx *data.Scope) error {
        return products.Create(ctx, tx, row)
    })
    if out.Err != nil {
        return "", fmt.Errorf("create product (%s): %w", out.State, out.Err)
    }
    return "created 42", nil
}
~~~

在空的开发表中运行一次以下命令。再次运行 `products add` 会遇到重复主键。实际应用应分配唯一编号，并根据[事务结果](database.md)决定是否重试。

~~~bash
hf generate .
go run . products add
go run . products list
~~~

`products.Find(ctx, db, 42)` 可按主键读取。`products.Delete(ctx, tx, 42)` 会写入删除时间，普通 `Find` 返回 `sql.ErrNoRows`，`List` 在分页前过滤已删除行。需要查看历史数据时调用 `products.WithDeleted().Find(ctx, db, 42)`。恢复操作使用 `products.Restore(ctx, tx, 42)`，在事务内执行。省略全部三个软删除选项时，`Delete` 会物理删除记录。

## 只更新变更列

假设用户修改商品标题时，仓库管理员同时改了分类。`Update` 会写入所有非主键字段。使用 `UpdateDirty` 可以只写本次编辑修改的列，让数据库保留管理员已经提交的新分类。

下面的函数可保存到 `modules/app/edit.go`。`before` 为编辑前读到的记录，`Track` 为一次编辑保留独立快照。

~~~go
package app

import (
    "context"
    "database/sql"

    "example.com/inventory/models"
    "github.com/hyperf/hf/src/data"
)

func renameProduct(ctx context.Context, db *sql.DB, before models.Product, title string) data.Outcome {
    products, err := productModel()
    if err != nil {
        return data.Outcome{State: data.NotStarted, Err: err}
    }
    edit, err := products.Track(before, func(p models.Product) models.Product { return p })
    if err != nil {
        return data.Outcome{State: data.NotStarted, Err: err}
    }
    next := edit.Current()
    next.Title = title
    if err := edit.Replace(next); err != nil {
        return data.Outcome{State: data.NotStarted, Err: err}
    }
    return data.Within(ctx, db, func(tx *data.Scope) error {
        return edit.Save(ctx, tx)
    })
}
~~~

- 用 `edit.IsDirty("title")` 判断是否更改，用 `edit.Dirty()` 读取当前变化。这里传 SQL 列名。只比较一次可直接用 `products.Dirty(before, next)` 取得有序列名。
- `edit.Save` 在外层事务确认提交后才推进基线。它以本次操作锁定的行和写后回读的行计算 `Changes()`，包含保存事件及数据库生成的变化，排除其他连接先前提交的修改。无变更时仍刷新基线，清空上次变化。回滚或结果未知时保留原编辑状态。
- 若同时编辑了标题和分类，只想先保存标题，可将回调内的返回语句改为 `return edit.SaveExcept(ctx, tx, func(dst *models.Product, src models.Product) { dst.CategoryID = src.CategoryID })`。函数只复制要暂缓的脏字段，保存前和回读后分别执行一次，须保持纯函数。写入事件仍能修改字段。提交后 `Original()` 使用库中分类，`Current()` 保留本地分类，两者仍不同时 `IsDirty("category_id")` 为真。
- 每个编辑器在一次事务中只保存一次，等 `Within` 返回再继续编辑。基线取自该次操作，后续再次写同一行需重新加载。如果提交前改动编辑器，提交回调会报错并保留新编辑。先判断 `out.State`，已提交但回调失败时不要重放写入，结果未知时先核对数据库。
- `DiscardChanges()` 撤销本地编辑。`SyncChanges()` 和 `SyncOriginal()` 仅操作本地快照，调用 `Save` 后无需再手动同步。
- 示例行只包含值字段。若使用切片、映射、指针或带可变内容的 `orm.JSON[T]`，克隆函数应复制底层数据。追踪器不能跨 goroutine 共享。
- `UpdateDirty` 不检测同列写入冲突，后写入者可能覆盖先前的修改。需要拒绝过期编辑时，在事务中增加版本检查。禁止直接编辑主键或软删除状态。

## 批量加载关联

给定一组分类编号，使用单个批量加载器取得每类商品。在 `modules/app/category.go` 增加以下函数。传入 `productModel()` 包装过的模型，关联查询就会沿用软删除过滤条件。

~~~go
package app

import (
    "context"

    "example.com/inventory/models"
    "github.com/hyperf/hf/src/database"
    "github.com/hyperf/hf/src/orm"
)

func byCategory(ctx context.Context, db database.Executor, ids []uint64) (map[uint64][]models.Product, error) {
    products, err := productModel()
    if err != nil {
        return nil, err
    }
    load := orm.Batch[uint64](db, products, "category_id")
    return orm.HasMany(ctx, ids, load, func(p models.Product) uint64 {
        return p.CategoryID
    })
}
~~~

`HasMany` 为没有匹配商品的分类保留空切片。`HasOne` 在同一键有多个结果时返回错误。多对多关系用 `ManyToMany` 先加载中间表，再按目标键加载。`Batch` 每组最多处理 500 个键，结果满页时继续请求下一页。多页必须一致时传入有稳定快照的事务。

## 模型事件与字段转换

`orm.Options.On` 在调用过程中同步执行，签名为 `func(context.Context, orm.Event, *models.Product) error`。写入使用保存点，事件返回错误可撤销该次写入。向外层回调继续返回错误会让整个事务回滚。

| 操作 | 同步事件 | `AfterCommit` 接收 |
| --- | --- | --- |
| 新建 | saving → creating → created → saved | `orm.Created` |
| 全量更新或确有变更的部分更新 | saving → updating → updated → saved | `orm.Updated` |
| 删除 | deleting → deleted | `orm.Deleted` |
| 恢复 | restoring → saving → updating → updated → saved → restored | `orm.Restored` |
| 查询 | 每条可见记录触发 retrieved | 无 |

无变更的 `UpdateDirty` 仍会读取并检查行，通常只触发 saving、saved，不发送更新通知。直接调用仓储会绕过模型事件和软删除保护。依赖事件实现[缓存失效](cache.md)时，请统一写入入口。

从已有 MySQL 表生成映射可使用 `hf make model --from-db Product products`，通过环境变量 `HF_MYSQL_DSN` 提供连接串。此操作与手写字段规格的生成命令二选一，已存在的文件不会被覆盖。默认要求单列主键，时间列可映射为 `sql.NullTime`。对于 JSON 或自定义字段可手写 `database.Model`，`Values` 按列顺序返回非主键参数，`Dest` 先返回主键指针，再返回各列指针。`orm.JSON[T]` 的 `Valid=false` 表示 SQL NULL，与有效 JSON 文档中的 `null` 不同。
