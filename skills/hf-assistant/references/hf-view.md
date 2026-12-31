# 翻译与可信 HTML 模板

实现多语言页面和模板渲染？金额和日期格式预处理选 [hf-toolkit](hf-toolkit.md)。

Render localized HF pages and migrate supported Blade directives.

## 实施步骤

1. `translation.New` 或 `translation.FromJSON` 建不可变目录，按请求传语言，`Get` 替换变量，`Choice` 按数量选择。`view.New` 预编译可信 HTML 模板，`Render` 只传所需数据，保留上下文转义。
2. `blade.New` （`github.com/hyperf/hf/view/blade`）只转换受支持的输出、条件与包含指令，如 `{{ $name }}` 和 `@if($paid)`。不运行 PHP。迁移时先检查包含关系，避免循环和未解析引用。旧版本可继续使用 `viewengine.Blade`。

## 核验

在目标版本运行 `go doc github.com/hyperf/hf/view/blade.New`，确认模板集合和渲染器接口，另用小样本验证语法。

## 场景一 · 并发多语言

- 前置 中英文词典，默认英文，模板含用户显示名与翻译文本。
- 操作 两个 goroutine 同时 `catalog.Get(locale, key, nil)` 并渲染，用户名用合成的尖括号文本。另访问仅英文和完全缺失的键。
- 预期 语言互不覆盖，HTML 特殊字符被转义，按回退语言再回退键名。
- 失败与清理 用 `go test -race ./...` 定位共享模型，恢复测试词典。

## 场景二 · 包含边界

- 前置 主模板包含子模板，子模板含条件输出。
- 操作 用 `blade.New(files)` 预编译再 Render。删除子模板重测，另把输出改成 `{!! $name !!}`。
- 预期 正常嵌套可渲染，缺引用在编译或渲染时显式失败，原始输出被拒。
- 失败与清理 记录模板名和不支持位置，恢复可信模板，勿通过跳过转义修复。

## PHP 对照边界

- 部分迁移 · `hyperf/translation`、`hyperf/view`、`hyperf/view-engine`
