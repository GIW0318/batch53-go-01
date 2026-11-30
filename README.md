# batch53-go-infra-cloud-02 / gang_schedule_coordinator

模块路径：`gsb/batch53-go-infra-cloud-02`
包名：`task`
实现文件：`gang_schedule_coordinator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud-02` 导入实现）

## 题面

周一上线前，一个四成员训练作业在容量只剩两个单位时被拆开启动：两个成员跑了起来，另外两个一直排队，半小时后前两个因等不到对端超时退出，整组白跑；同一队列里高权重的新作业不断插到最前面，已经等了一上午的老作业始终轮不到；还有一次预留发出，值班同学在确认启动之前撤销了组，预留却没有释放，容量整夜挂在一个不存在的组上。问题落在模块 gsb/batch53-go-infra-cloud-02 的 gang_schedule_coordinator.go，包名为 task，类型 GangScheduleCoordinator，测试经 gsb/batch53-go-infra-cloud-02 导入。

关键方法签名保持如下：

NewGangScheduleCoordinator(cfg GangConfig) *GangScheduleCoordinator
SetNow(now time.Time)
SubmitGroup(spec GroupSpec) (GroupStatus, error)
CancelGroup(name string) error
QueuePosition(name string) (int, error)
TryReserve(name string) (Reservation, error)
ConfirmStart(name string) error
ReportMember(name, member string, ready bool) error
ReclaimExpired() (int, error)
Group(name string) (GroupStatus, bool)
ReservationOf(name string) (Reservation, bool)
Stats() GangStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 组名为空白、队列名为空白或成员列表为空时提交被拒绝，分别返回 ErrInvalidGroup、ErrInvalidQueue 与 ErrInvalidMembers，被拒绝的组不占队列名额也不产生预留。
2. 组名在同一协调器内唯一，重复提交返回 ErrGroupExists，已有组的状态与队列位置不变。
3. 权重只接受 1 到 10 的整数，其余值返回 ErrInvalidWeight，被拒绝的组不进入队列。
4. 单组成员数超过上限返回 ErrMemberLimit；最小成员数必须落在 1 与成员数之间，大于当前成员数时提交直接拒绝，不进入排队。
5. 同一队列内组数达到上限后新组返回 ErrQueueFull 并被拒绝，其它队列不受影响，现有组的位置保持不变。
6. 排队顺序先看等待档：组等待每满一个配置的档位窗口就晋升一档，档位高者优先；同一档内权重高者优先，权重相同按提交先后。高权重组不能越过等待更久、档位更高的组。
7. QueuePosition 返回从一开始的位置，只对排队中的组有效；已预留、启动中、运行中、已取消的组查询位置返回 ErrInvalidState。
8. 预留一次性覆盖成员列表中前最小成员数个成员，容量按成员数计费；任何一个成员预留不到容量时整组不占用容量、保持排队，不允许部分成员先启动，高权重组也一样等待。
9. 同一组同时只能有一个有效预留；重复预留返回已有预留及标识，不重复占用容量，并发重复预留也必须得到同一个标识。
10. 预留从创建时刻起算超时；超时未确认启动的组记为已过期并释放全部预留，随即自动重新排队，排在当前所有排队组之后，已就绪成员不能单独保留容量，也不能悄悄退出队列。
11. 只有已预留的组可以确认启动并进入启动中，未预留的组确认启动返回 ErrNoReservation；启动中按预留成员逐个上报就绪，全部就绪才进入运行中；任一成员上报失败，整组取消并释放容量；非启动中的组上报成员返回 ErrInvalidState。
12. 快照包含队列顺序、组状态、预留及其到期时刻；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态，恢复后已取消的组不得复活，已过期未确认的预留不得重新占用容量。

硬性约束：提交、预留、确认与回收在协调器级临界区完成，并发预留同一组只能产生一条预留记录、容量只计一次；快照必须原子读取，恢复要么全成要么全不成，重启后队列顺序与预留不得丢失；单队列组数、单组成员数与预留记录数都是硬上限，达到上限时拒绝新组或新预留，保留现有预留。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发预留、等待档公平与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch53-go-infra-cloud-02
go test ./...
```
