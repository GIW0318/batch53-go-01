# batch53-go-safety-vuln-02 / android_component_auditor

模块路径：`gsb/batch53-go-safety-vuln-02`
包名：`task`
实现文件：`android_component_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln-02` 导入实现）

## 题面

应用商店抽检时发现一款播放器的内部播放服务能被任意第三方应用直接拉起，另一款工具类应用把导出属性留空却挂着浏览器意图过滤，实际同样可被外部唤起；审计报告还把同一个组件的三条意图过滤记成三次暴露面，复核同学无法判断到底有几处入口。问题集中在模块 gsb/batch53-go-safety-vuln-02 的 android_component_auditor.go，包名 task，类型 AndroidComponentAuditor，测试经 gsb/batch53-go-safety-vuln-02 导入。该类型需要补齐应用登记、清单解析、组件枚举、导出判定、权限保护判定、意图过滤分析与暴露结论。

关键方法签名保持如下：

NewAndroidComponentAuditor(cfg AuditConfig) *AndroidComponentAuditor
RegisterApplication(appID string, manifest AppManifest) error
MergeSplitPackages(appID string, parts []AppManifest) error
ParseManifest(appID string) (ManifestSummary, error)
EnumerateComponents(appID string) ([]Component, error)
ExportedState(appID, componentName string) (ExportState, error)
CheckPermissionLevel(appID, permission string) (string, error)
AnalyzeIntentFilters(appID, componentName string) ([]FilterHit, error)
ExposureVerdict(appID string) (ExposureVerdict, error)
Debuggable(appID string) bool
ExportSnapshot() ([]byte, error)
RestoreSnapshot(data []byte) error

需要修好的行为：

1. 应用标识为空白时登记拒绝并返回 ErrInvalidApp，清单里的包名与标识不一致同样拒绝。
2. 同一应用内组件名重复时整份登记失败并返回 ErrDuplicateComponent，已登记的旧内容不得被部分覆盖。
3. 显式声明导出的组件判定为可导出，原因记为 explicit。
4. 显式声明不导出的组件即使带意图过滤也不算可导出，原因记为 not_exported。
5. 未声明导出但带意图过滤的组件按隐式导出处理，原因记为 implicit_filter。
6. 未声明导出且没有意图过滤的组件不算可导出。
7. 权限保护只看声明级别：普通级与未定义级不算受保护，危险级与签名级算受保护；签名级权限即使调用方与声明方同签名也按受保护处理。
8. 组件引用了未声明的权限时按未定义级处理，不得抛错也不得当成受保护。
9. 同一组件被多条意图过滤命中只算一条暴露，Entry 取声明顺序里的第一个动作；意图过滤分析按声明顺序逐条列出每个动作与类别。
10. 组件数、意图过滤数、权限声明数三项超过配置上限时返回对应错误，整份登记失败，不得截断或先登记再报错。
11. 分包合并按组件名合并：同名组件的意图过滤取并集去重，暴露计数按唯一组件算；调试开关打开的应用要单独标为可调试，不能把调试状态折进普通暴露计数。
12. 快照包含应用、组件、权限与合并结果，超过配置上限返回 ErrSnapshotTooLarge；恢复整体替换现有状态，载荷损坏返回 ErrBadSnapshot 且不动当前数据。

硬约束：登记、合并与结论生成会被多个审核协程并发调用，同一应用在一次判定里只能看到一份完整清单，导出快照时不得读到半合并的应用；合并与恢复都是全量生效或全量不生效，进程重启后合并结果、权限声明与暴露计数必须原样恢复；三项数量上限是硬顶，不允许先收下再裁剪。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发审核与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
