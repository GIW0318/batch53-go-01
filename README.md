# batch53-go-safety-sys2-05 / scsi_pr_guard

模块路径：`gsb/batch53-go-safety-sys2-05`
包名：`task`
实现文件：`scsi_pr_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-sys2-05` 导入实现）

## 题面

存储控制器做了一次主备切换，之后 SAN 侧连着报了三起问题：一台已经注销注册的旧主机还在往预留出去的逻辑单元写，落盘的数据被新主机的校验任务判成脏块；同一台主机的四条多路径把同一个注册键各注册了一次，抢占时旧代码把它算成四个持有者，清理只清掉一个；控制器重启后注册表和预留代际对不上，旧路径拿着上一代代际继续放行。复盘发现，注册、预留、抢占和写入检查四处各维护一份状态，代际没有先提升就清理注册者，同一主机的多路径也没有按主机结算。问题集中在模块 gsb/batch53-go-safety-sys2-05 的 scsi_pr_guard.go，包名 task，类型 PersistentReservationGuard，测试经 gsb/batch53-go-safety-sys2-05 导入。

关键方法签名保持如下：

NewPersistentReservationGuard(cfg GuardConfig) *PersistentReservationGuard
Register(lun, host string, key uint64, path string) (Registration, error)
Unregister(lun, host string, key uint64) error
Reserve(lun, host string, key uint64, resType string) (Reservation, error)
Release(lun, host string, key uint64) (uint64, error)
Preempt(lun, host string, key uint64) (PreemptResult, error)
CheckWrite(lun, host string, key uint64, generation uint64) error
Registrants(lun string) []string
Generation(lun string) (uint64, error)
Holder(lun string) (string, error)
CleanupHost(host string) int
Snapshot() ([]byte, error) / Restore(data []byte) error

需要修好的行为：

1. 逻辑单元、主机或路径为空，注册键为零时拒绝注册，不占注册者名额。
2. 同一逻辑单元上注册键已被另一主机占用时拒绝；同一主机同一键的多条路径按一台主机去重，只计一个注册者。
3. 注册者数达到上限时拒绝新注册，保留现有注册与预留。
4. 未注册的主机不得建立预留；预留类型只接受写独占、独占访问、仅注册者可写三种，其余整份拒绝。
5. 同一逻辑单元已有预留时，第二个主机建立预留失败，持有者仍是原主机，代际不变。
6. 建立预留后第一次代际为一；没有预留的已登记逻辑单元代际为零且查询不报错；释放只允许持有者本人执行，释放成功后代际加一并清空持有者。
7. 抢占要求请求方已注册且存在预留；抢占先提升代际再清理旧持有者的注册，旧持有者不出现在剩余名单；自己抢占自己拒绝。
8. 写入检查按代际、主机与键三重核对：代际落后报旧代际错误，非持有者报非持有者错误，两者都满足才放行。
9. 抢占后原持有者的在途写按新代际结算，不得再被放行；旧键在新代际下视为未注册。
10. 仍持有预留的主机不得注销注册；注销不存在的键报未注册，已释放的键可以正常注销。
11. 按主机清理移除该主机在所有逻辑单元上的注册，并释放它持有的预留，代际随之加一；返回受影响的逻辑单元数。
12. 快照保留注册表、预留归属与每个逻辑单元的代际；控制器重启恢复后旧代际的写入继续被拒绝，代际不得回退。

硬性约束：同一逻辑单元的注册、预留、抢占与释放按代际串行结算，抢占必须先提升代际再动注册表，任何并发组合都不能让两个主机同时成为持有者；同一主机的多路径只算一个注册者，清理与注销不得把别人的注册一并删掉；注册者数与预留记录数都是硬上限，超限拒绝而不是挤掉现有预留；快照恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发注册与控制器重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
