# batch53-go-infra-cloud2-01 / preemption_victim_selector

模块路径：`gsb/batch53-go-infra-cloud2-01`
包名：`task`
实现文件：`preemption_victim_selector.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud2-01` 导入实现）

## 题面

周三凌晨，在线业务集群扩容时连续出现同一类工单：高优先级的支付服务因为找不到能放下的节点一直处于等待状态，值班同学手工删掉两个低优先级的批处理 Pod 才调度成功；第二天复盘又发现，有一批服务的可用副本在同一时刻被削到只剩一个，告警与发布窗口正好撞在一起；还有一次两名调度员同时处理同一个节点，两个高优先级负载各自认领了同一批受害者，最终被驱逐的 Pod 数量翻倍。问题落在模块 gsb/batch53-go-infra-cloud2-01 的 preemption_victim_selector.go，包名为 task，类型 PreemptionVictimSelector，测试经 gsb/batch53-go-infra-cloud2-01 导入。

关键方法签名保持如下：

NewPreemptionVictimSelector(cfg SelectorConfig) *PreemptionVictimSelector
RegisterPod(pod PodSpec) error
RemovePod(id string) error
Pods() []PodSpec
Victims(preemptor, node string, at int64) ([]string, error)
Reserve(preemptor string, victims []string) error
Release(preemptor string) error
Explain(preemptor string) (Decision, error)
Reserved(preemptor string) (Reservation, bool)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. Pod 标识、节点或工作负载为空白，优先级或中断预算为负时注册拒绝并返回 ErrInvalidPod；重复标识返回 ErrPodExists，不得覆盖原记录。
2. Victims 只考察同节点且优先级严格低于抢占者的 Pod，顺序按优先级、驱逐成本、标识依次升序，同一输入必须稳定。
3. 受害者逐颗累加，释放的 CPU 与内存同时覆盖请求后立即停止；凑不齐返回 ErrNoSafeVictims，不产生预留。
4. 任一候选会让所属工作负载在驱逐后跌破中断预算时必须跳过；因此凑不齐就整体失败，不允许部分驱逐。
5. 抢占者未注册或时间戳为负时分别返回 ErrInvalidPreemptor 与 ErrInvalidTime，且不得改写已有决策。
6. Reserve 必须一次占住全部受害者：不存在、跨节点、优先级不低于抢占者、已被预留或重复出现都返回 ErrVictimUnavailable，不留半套占位。
7. 同一抢占者重复 Reserve 返回 ErrAlreadyReserved；预留成功后 Reserved 可读出结果，被预留的 Pod 不再进入其他抢占者的候选集。
8. Release 释放整笔预留并让受害者重新参与候选；对没有预留的抢占者调用不改变任何状态。
9. Explain 回放最近一次决策，含节点、时间戳、受害者、释放资源与预留标记；没有决策返回 ErrNoDecision。
10. RemovePod 删除登记项，未知标识返回 ErrPodNotFound；删除已被预留的受害者时连带撤销整笔预留。
11. Pod 总数、单节点候选数与预留数超限分别返回 ErrPodLimit、ErrCandidateLimit、ErrReservationLimit，不得靠追加绕过。
12. 快照保存 Pod、优先级、成本、中断预算、预留与决策；恢复后未完成预留继续有效，载荷损坏返回 ErrBadSnapshot 且不破坏现状。

硬性约束：选择、预留与释放必须在同一临界区完成，并发预留不得让同一受害者进入两份占位，也不得看到半更新的候选集；快照必须原子读取，恢复要么全成要么全不成，重启后预留与中断预算继续生效；Pod 数、单节点候选数与预留数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发预留与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
