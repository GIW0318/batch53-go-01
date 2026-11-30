# batch53-go-sys-virt2-03 / guest_clock_sync_guard

模块路径：`gsb/batch53-go-sys-virt2-03`
包名：`task`
实现文件：`guest_clock_sync_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt2-03` 导入实现）

## 题面

虚拟机批量暂停再恢复之后，运维连续处理了多起投诉。一台承载计费任务的来宾恢复后墙钟直接跳了十几个小时，补跑任务把前一天的对账重放了两遍；另一台在宿主机校时之后时钟倒退了四秒，看门狗判定时钟异常，把正在写的日志整段截断；还有一批机器每次恢复都会出现长时间卡顿，来宾里的定时器同一秒内被触发上千次。监控曲线还显示，暂停期间墙钟并没有停住，而是跟着宿主机一起走，恢复时又一次性补齐，所有补偿都堆在同一帧。复盘发现，暂停期间时钟没有冻结，恢复后的补回一次跳完，宿主机回拨时又直接改了单调时钟。问题落在模块 gsb/batch53-go-sys-virt2-03 的 guest_clock_sync_guard.go，包名 task，类型 GuestClockSyncGuard，现有方法都还没有实现。

公开接口保持如下：
NewGuestClockSyncGuard(policy ClockPolicy) *GuestClockSyncGuard
SetPolicy(policy ClockPolicy) error
Observe(guestID string, reading GuestClock) error
Suspend(guestID string, at time.Time) error
Resume(guestID string, at time.Time) error
Adjust(guestID string, offset time.Duration) error
Step(guestID string) (ClockState, error)
State(guestID string) (ClockState, error)
Pending(guestID string) (int, error)
Guests() []string
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 来宾标识为空白返回 ErrInvalidGuest；未登记的来宾执行 Suspend、Resume、Adjust、State 或 Pending 返回 ErrGuestNotFound。
2. 首次 Observe 建立来宾时钟，代际从 1 起，漂移为零；后续 Observe 以单调读数推算墙钟期望值，偏差记入 Drift，墙钟与单调时钟更新为本次读数。
3. 观测漂移的绝对值超过 MaxDrift 时返回 ErrDriftExceeded，且不得改动已有墙钟、单调时钟与漂移记录。
4. 来宾数量达到 MaxGuests 时，新来宾的首次 Observe 返回 ErrGuestLimit，已登记来宾不受影响，拒绝不得留下半条记录。
5. 暂停期间拒绝 Observe 与 Adjust，返回 ErrGuestPaused；重复 Suspend 返回 ErrAlreadySuspended。
6. 未暂停时 Resume 返回 ErrNotSuspended；Resume 时刻早于暂停时刻返回 ErrTimeWentBackwards，并保持暂停。
7. 暂停期间墙钟与单调时钟都不前进，Resume 之后恢复推进，暂停区间要记入状态。
8. Adjust 的绝对偏移不超过 MaxSingleStep 时当次生效，方向与大小按入参，Pending 保持为零。
9. 超过 MaxSingleStep 的调整要拆成多段排队，排队段数超过 MaxQueue 返回 ErrQueueFull 且不改变墙钟；Step 每次推进一段，队列耗尽后 Pending 归零。
10. SetPolicy 的漂移阈值、单步上限、队列长度与来宾上限都必须为正，否则返回 ErrInvalidPolicy 并沿用旧策略。
11. 快照保存墙钟、单调时钟、暂停区间、校正队列与代际，恢复后未完成的校正继续；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：单调时钟只增不减，暂停恢复、校时与回拨都不得让它后退；恢复后的墙钟补回不能一次跳变超过单步上限，必须通过队列分段追平；同一来宾的 Observe、Adjust、Resume 与 Step 串行执行，并发下不得出现半更新；来宾数、队列长度与漂移阈值都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；暂停恢复、分段追平与并发观测请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
