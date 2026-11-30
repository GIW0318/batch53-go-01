# batch53-go-safety-sys2-03 / rt_runtime_guard

模块路径：`gsb/batch53-go-safety-sys2-03`
包名：`task`
实现文件：`rt_runtime_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-sys2-03` 导入实现）

## 题面

一次批处理迁移之后，值班组连着处理了三起故障：一组离线转码任务被提成实时优先级，把同机的交互服务饿到超时；运维把某租户的实时预算下调了一半，正在运行的任务照旧跑满整个周期，下一周期才看到变化，中间那段时间的投诉没法解释；一台节点重启后周期起点被清零，额度提前补满，本该被节流的任务多跑了一轮。复盘发现预算登记、准入、扣减和周期补充各写各的，优先级只在入口看了一眼，快照也没有把周期与剩余额度带上。问题集中在模块 gsb/batch53-go-safety-sys2-03 的 rt_runtime_guard.go，包名 task，类型 RtRuntimeGuard，测试经 gsb/batch53-go-safety-sys2-03 导入。

关键方法签名保持如下：

NewRtRuntimeGuard(cfg GuardConfig) *RtRuntimeGuard
RegisterGroup(spec BudgetSpec) error
Admit(task TaskSpec, costMs int, nowMs int64) (Decision, error)
Charge(taskID string, costMs int) error
NextPeriod(group string, nowMs int64) (Usage, error)
AdjustBudget(group string, budgetMs int) error
ExitTask(taskID string) error
TaskState(taskID string) (string, error)
GroupUsage(group string) (Usage, error)
Snapshot() ([]byte, error) / Restore(data []byte) error

需要修好的行为：

1. 组名或租户为空、周期或预算非正、优先级上限为负时拒绝登记，不占组名额。
2. 同一组名重复登记拒绝，已登记组的周期、预算与任务不受影响。
3. 节点组数达到上限时拒绝新组，已在运行的组保留原额度。
4. 请求优先级超过组上限直接拒绝，不得降级放行，也不得扣减预算或占用任务位。
5. 预算足够时准入成功并按开销原子扣减，返回剩余额度；首次准入把周期起点记为当前时刻，剩余额度按毫秒计，不允许出现负数。
6. 预算不足时任务进入已节流，剩余额度保持不变，等下一周期补充后再恢复。
7. 同一任务标识重复准入按幂等返回首次结论并标记重复，不重复扣减、不重复占任务位。
8. 组内活动任务数达到上限时拒绝新任务；任务退出后释放名额，已退出任务不再参与扣减与统计。
9. 追加扣减不足时整笔拒绝，任务转已节流，剩余额度保持原值；扣减不得把额度扣成负数。
10. 周期未到时推进周期报错；周期到时剩余额度补满，已节流任务恢复为可运行；跨过周期边界但未推进的请求仍记在原周期。
11. 预算调整只影响下一次补满，当前周期剩余额度与已运行任务不变，不立即节流。
12. 快照保留组、任务状态、优先级上限、周期起点与剩余额度；恢复后从原周期起点继续补充，不提前回满；恢复载荷损坏时报错并完整保留当前账本。

硬性约束：同一组内并发准入必须按剩余预算原子扣减，任何并发组合都不能透支；周期补充与任务恢复在同一临界区完成，快照读取不得看到半更新的额度；节点组数、每组任务数与单次周期预算都是硬上限，超限一律拒绝而不是排队等待。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发准入与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
