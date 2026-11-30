# batch53-go-infra-sre2-04 / degradation_switch_graph

模块路径：`gsb/batch53-go-infra-sre2-04`
包名：`task`
实现文件：`degradation_switch_graph.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre2-04` 导入实现）

## 题面

一次数据库维护前，值班同学按依赖图把底层存储开关关掉，结果上层应用开关还亮着，请求继续打到已停机的库上；恢复时又先开了应用开关，健康检查还没通过就放量，报错持续了二十分钟。另一次同一组的蓝绿两个开关被同时置为降级，流量无处可去；交接班时旧负责人按住手里的界面又点了一次降级，把新负责人刚恢复的开关重新关掉。问题定位在模块 gsb/batch53-go-infra-sre2-04 的 degradation_switch_graph.go，包名 task，类型 DegradationSwitchGraph，请修好开关依赖图与安全恢复。

关键方法签名保持如下：

NewDegradationSwitchGraph(cfg GraphConfig) *DegradationSwitchGraph
Register(spec SwitchSpec) error
AddDependency(dependent, dependency string) error
Disable(id, actor string) ([]SwitchChange, error)
Enable(id, actor string) ([]SwitchChange, error)
RequestRecovery(id string, now, due time.Time) (RecoveryRequest, error)
RecoverDue(now time.Time) ([]SwitchChange, error)
StateOf(id string) (Switch, error)
TransferOwnership(id, newOwner string) error
SetHealth(id string, healthy bool) error
Stats() GraphStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 登记要求标识与所有者非空，重复标识返回 ErrDuplicateSwitch，空白输入返回 ErrInvalidSwitch，被拒绝的登记不得留下半条节点。
2. 依赖边只能建立在已登记的开关之间，自依赖或成环时返回 ErrDependencyCycle，拒绝后不得留下半条边。
3. 关闭一个开关时按依赖反序传播，所有依赖它的开关先进入降级，最后才轮到它自己；返回的变更列表要按实际施加顺序给出。
4. 重复下发相同状态幂等成功，返回空变更列表且版本号保持不变，不得把版本号刷高。
5. 只有所有者能切换所辖开关，他人下发返回 ErrNotOwner；所有权变更期间旧所有者按旧版本提交的请求一律拒绝，不按最后写入生效。
6. 同一互斥组同一时刻最多一个开关处于降级态，第二个成员关闭返回 ErrMutexConflict，且不得改动任何状态。
7. 恢复要求该开关依赖的所有上游都已恢复，任一上游仍降级返回 ErrUpstreamNotReady。
8. 恢复还要求所有上游健康信号正常，上游健康为假时同样返回 ErrUpstreamNotReady，不得先放量再观察。
9. 恢复等待时长有上限，请求的等待超过上限返回 ErrRecoveryWaitTooLong；合法请求进入待恢复队列，到期前不得提前生效。
10. 到期自动恢复只在所有前置条件都满足时生效；条件不满足时保持降级并留下告警，不得强行恢复。
11. 开关数量与依赖深度都是硬上限，依赖深度按最长依赖链的边数计，超限分别返回 ErrSwitchLimit 与 ErrDependencyDepth，超限的边或节点不得落库。
12. 快照保存开关状态、依赖边、版本号与待恢复请求，恢复后未完成的恢复请求按原目标继续；快照损坏返回 ErrBadSnapshot 且不破坏当前图。

硬性约束：切换与恢复并发时以开关版本判定，同一次状态变化只能产生一个版本号，依赖传播与互斥校验必须在同一临界区完成；快照必须原子读出，恢复要么全成要么全不成；开关数、依赖深度、恢复等待时长都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发切换与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径为 `gsb/batch53-go-infra-sre2-04`，根包 `task`，用例位于 `tests/`。
