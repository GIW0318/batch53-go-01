# batch53-go-sys-virt-05 / vm_power_arbiter

模块路径：`gsb/batch53-go-sys-virt-05`
包名：`task`
实现文件：`vm_power_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt-05` 导入实现）

## 题面

月末批量运维时，一台宿主上的电源操作接连出错：值班同学连点两次启动，虚拟机同时跑了两条开机流程，最后一条把另一条顶掉；一台虚拟机发出优雅关机后，来宾迟迟不响应，平台一直停在关闭中，既不断电也不释放容量；还有一台从挂起恢复时用了旧的启动代际，恢复出来的是一份过期内存，业务数据回退；另一次宿主容量已满，启动请求却把虚拟机改成了启动中，再报容量不足。问题落在模块 gsb/batch53-go-sys-virt-05 的 vm_power_arbiter.go，包名为 task，类型 VmPowerArbiter，测试经 gsb/batch53-go-sys-virt-05 导入。

关键方法签名保持如下：

NewVmPowerArbiter(cfg PowerConfig) (*VmPowerArbiter, error)
SetNow(now time.Time)
Register(vmID string) (VMRecord, error)
Start(vmID string) (PowerOp, error)
RequestShutdown(vmID string) (PowerOp, error)
ForceOff(vmID string) (PowerOp, error)
Reset(vmID string) (PowerOp, error)
Pause(vmID string) (PowerOp, error)
Resume(vmID string) (PowerOp, error)
Suspend(vmID string) (PowerOp, error)
RestoreSuspended(vmID string, generation int) (PowerOp, error)
Confirm(opID string) (VMRecord, error)
Tick() ([]PowerOp, error)
State(vmID string) (VMRecord, error)
PendingOp(vmID string) (PowerOp, bool)
Stats() PowerStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 虚拟机标识必须非空且唯一；同一台虚拟机同一时间只允许一个待执行电源操作，重复启动或重复关机返回当前操作并报进行中。
2. 启动只能从已关闭或失败进入启动中并占用宿主容量；容量不足时整单拒绝，虚拟机保持原状态而不是改到启动中。
3. 启动确认后进入运行中并继续持有容量；确认未知或已经结束的操作返回未找到。
4. 优雅关机只能从运行中或已暂停发起，进入关闭中并继续占用容量直到确认关闭；确认后释放容量回到已关闭。
5. 优雅关机超过宽限期仍未确认时自动转为强制断电，不无限等待来宾；强制断电释放容量并保持原启动代际。
6. 暂停释放 CPU 但保留内存与容量，暂停确认后进入已暂停；恢复运行只能从已暂停进入运行中，不额外占用容量。
7. 挂起在确认后持久化状态并释放容量；从挂起恢复只能使用与挂起时一致的代际，代际不匹配整单拒绝且虚拟机保持已挂起。
8. 复位保持运行状态并递增启动代际；代际号有上限，达到上限后复位与新的启动被拒绝并保持当前状态。
9. 强制断电立即回到已关闭并释放容量，不改变启动代际；对已有待执行操作的虚拟机，强制断电按进行中处理。
10. 并发的状态查询看到最近一次已提交状态，未完成操作显示为进行中；统计要给出虚拟机数、运行、暂停、挂起、失败、容量占用与待执行操作数。
11. 快照要包含电源状态、待执行操作、启动代际和容量占位；恢复后启动中、关闭中、暂停中、挂起中的虚拟机转为失败而不是继续，已挂起虚拟机保持挂起并保留其代际。
12. 登记、启动、确认、关机与恢复必须在同一临界区完成，并发启动只能产生一个待执行操作；单宿主虚拟机数、代际上限与迁移记录数都是硬上限。

硬性约束：宿主容量与虚拟机数是硬上限，启动与恢复必须整单成功或整单拒绝；状态迁移与容量占位必须原子完成，并发启动不得产生两个待执行操作；快照读取必须保持容量占位与挂起代际一致，恢复后不得出现容量泄漏或已挂起状态丢失。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发启动、宽限期与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
