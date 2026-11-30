# batch53-go-sys-virt2-05 / boot_entry_fallback

模块路径：`gsb/batch53-go-sys-virt2-05`
包名：`task`
实现文件：`boot_entry_fallback.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt2-05` 导入实现）

## 题面

一次内核升级之后，一批虚拟机在重启循环里出不来。值班先看到的是同一台机器每隔几十秒重启一次，日志里每次都在尝试同一个引导项，尝试计数始终是零；换到备用引导项也失败之后，系统没有停下来，而是继续在几个坏项之间来回跳，直到机房把电源摘掉；还有几台机器的人工维护引导被自动重启覆盖，最后可用配置指向了一个已经被移除的旧项，新装的系统一次都没进去。复盘发现，引导项的顺序、尝试次数与最后可用配置没有统一记账，一次性引导项在失败后还会被当成常规项重新使用。问题落在模块 gsb/batch53-go-sys-virt2-05 的 boot_entry_fallback.go，包名 task，类型 BootEntryFallback，现有方法都还没有实现。

公开接口保持如下：
NewBootEntryFallback(opts FallbackOptions) *BootEntryFallback
AddEntry(entry BootEntry) error
RemoveEntry(id string) error
SetOrder(ids []string) error
SetOneTime(id string, oneTime bool) error
BeginBoot() (BootAttempt, error)
ReportResult(token string, success bool) (BootOutcome, error)
MarkGood(id string) error
LastGood() (string, bool)
MaintenanceMode() bool
Entries() []BootEntry
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 引导项标识与名称都为空白、或尝试次数为负时返回 ErrInvalidEntry；标识重复返回 ErrDuplicateEntry；条目数达到 MaxEntries 返回 ErrEntryLimit。
2. 尝试次数填写为零时取配置里的默认值；Entries 按当前顺序返回登记项，一次性标记默认关闭。
3. SetOrder 只接受已登记的标识且不得重复，未知标识返回 ErrUnknownEntry，重复或空序列返回 ErrInvalidOrder。
4. 顺序长度超过 MaxFallbackDepth 返回 ErrDepthExceeded，原顺序保持不变。
5. BeginBoot 从顺序中挑选第一个未耗尽且未消费的条目，返回令牌与条目标识，每次引导代际加一。
6. 条目的尝试次数在 BeginBoot 时计入，ReportResult 只判定结果，不得重复计入；重复或过期令牌返回 ErrStaleAttempt。
7. 上报失败后下一次引导从当前项之后继续扫描，到末尾后从头开始，回退到下一个可用条目；上报成功更新最后可用项，并在结果里写出它。
8. 尝试次数耗尽的条目在后续引导中被跳过；全部条目都耗尽时进入维护引导，保持可查询并停止自动重试。
9. MarkGood 只接受已登记的标识，未知返回 ErrUnknownEntry；没有成功引导时 LastGood 为空。
10. 移除最后可用项时清除该标记并回退到当前顺序里的第一项；快照保存顺序、尝试计数、最后可用项与引导代际，恢复后已消费的一次性条目不还原为常规项；载荷损坏返回 ErrBadSnapshot。

硬性约束：同一时刻只允许一个未上报的引导尝试，重复 BeginBoot 返回 ErrAttemptActive；引导开始与结果上报按引导代际串行，旧代际的结果不得覆盖新代际的最后可用项；条目数、单项尝试次数与回退深度都是硬上限；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；一次性引导、维护引导与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
