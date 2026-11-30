# batch53-go-safety-sys2-02 / kexec_image_guard

模块路径：`gsb/batch53-go-safety-sys2-02`
包名：`task`
实现文件：`kexec_image_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-sys2-02` 导入实现）

## 题面

上周机房做了两轮内核升级演练，一轮是计划内重启，一轮是模拟崩溃后的自动重启。演练汇总出三件事：有一次崩溃重启引导的是写到一半的镜像，机器起来后根文件系统直接只读；有一次计划内重启和崩溃重启共用一份暂存镜像，同一张引导票据被两条路径分别用掉，事后判断不出是谁引导的；还有一次初始内存盘在校验之后被替换，引导时却沿用了旧摘要。复盘把根因归到引导票据没有绑定镜像摘要、校验与引导之间缺一次复核、两条重启路径各记各的状态。问题集中在模块 gsb/batch53-go-safety-sys2-02 的 kexec_image_guard.go，包名 task，类型 KexecImageGuard，测试经 gsb/batch53-go-safety-sys2-02 导入。

关键方法签名保持如下：

NewKexecImageGuard(cfg GuardConfig) *KexecImageGuard
StageImage(node string, spec ImageSpec) (Slot, error)
VerifySlot(slotID string) (Slot, error)
ReplaceImage(slotID string, spec ImageSpec) error
IssueTicket(slotID, path string) (Ticket, error)
CommitBoot(ticketID string) (BootResult, error)
RevokeTicket(ticketID string) error
MarkFailed(slotID, reason string) error
SlotsFor(node string) []Slot
Slot(slotID string) (Slot, bool)
CleanupNode(node string) int
Snapshot() ([]byte, error) / Restore(data []byte) error

需要修好的行为：

1. 节点、发布标识、内核路径、内存盘路径或摘要为空时拒绝暂存，不占用槽位。
2. 未带受信签名的镜像一律拒绝，已暂存镜像不受影响。
3. 内核与内存盘路径必须包含同一发布标识，任一不匹配即拒绝，不得靠文件名后缀猜配对。
4. 命令行只允许 quiet 以及 console、root、crashkernel 三类带值项；出现其它项整份拒绝，不做裁剪放行。
5. 暂存成功进入已暂存状态并分配槽位号，槽位按创建顺序返回；节点槽位上限是硬顶。
6. 校验只接受已暂存槽位，通过后记录校验摘要并进入已校验状态；未校验槽位不得签发任何票据。
7. 计划内重启与崩溃重启都必须先校验，崩溃路径不得绕过；同一暂存槽被两条路径同时引用时只保留一张未使用票据，先签发者持有。
8. 票据绑定本次镜像摘要与槽位，路径写明计划内或崩溃，签发票据后槽位置为已签发票据；镜像在校验后被替换，槽位回到已暂存、原票据作废，必须重新校验才能再签发。
9. 引导提交只能用一次：成功后槽位置为已引导、票据置为已使用；再次提交同一票据报错，且槽位不得回到可引导状态；调用方标记为已失败的槽位不得再签发票据；提交结果写明节点、槽位、票据、路径与已引导状态。
10. 撤销未使用票据后该票据立即失效，槽位回到已校验；已使用票据不可撤销。
11. 清理只移除已失败与已引导的槽位，保留已暂存与已校验的槽位；超限时先清已失败，再清已引导，仍不足则拒绝新暂存并保留原槽位。
12. 快照保留槽位、校验摘要、票据使用状态与路径归属；恢复后再次提交已使用票据必须失败。

硬性约束：票据一次性使用并绑定镜像摘要，任何路径都不能凭旧票据引导替换过的镜像；同一节点的暂存、校验、签票与清理在临界区内串行结算，并发暂存不得突破槽位上限；槽位数与票据数都是硬上限，不允许靠追加记录绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；崩溃路径与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
