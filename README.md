# batch53-go-infra-cloud2-04 / topology_spread_planner

模块路径：`gsb/batch53-go-infra-cloud2-04`
包名：`task`
实现文件：`topology_spread_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud2-04` 导入实现）

## 题面

拓扑分布上线后，两个可用区的节点使用率长期一边倒：一个区堆满同应用的 Pod，另一个区几乎空着，调度器却一直往满的一侧放；有几次明明只观测到两个区，配置里要求至少三个域，调度仍然放行；复盘日志里还发现同一个 Pod 被两个节点同时算进了域计数，偏斜数字对不上。问题落在模块 gsb/batch53-go-infra-cloud2-04 的 topology_spread_planner.go，包名为 task，类型 TopologySpreadPlanner，测试经 gsb/batch53-go-infra-cloud2-04 导入。

关键方法签名保持如下：

NewTopologySpreadPlanner(cfg PlannerConfig) *TopologySpreadPlanner
SetConstraints(constraints []Constraint) error
Constraints() []Constraint
Observe(node NodeInfo, pods []PodInfo) error
Nodes() []string
DomainCounts(constraint string) (map[string]int, error)
Score(pod PodInfo, node string) (Score, error)
Feasible(pod PodInfo, node string) (bool, error)
Explain(pod PodInfo, node string) ([]string, error)
Rebalance(pod PodInfo) ([]string, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 约束名为空白或重复、拓扑键为空、maxSkew 小于一、minDomains 为负、whenUnsatisfiable 不是两个允许值之一，均返回 ErrInvalidConstraint；约束数超过上限返回 ErrConstraintLimit。
2. Observe 要求节点名非空，Pod 标识非空且所属节点与入参一致，否则返回 ErrInvalidNode 或 ErrPodNodeMismatch；同一批里 Pod 标识重复返回 ErrDuplicatePod。
3. 同一节点再次观察时整批替换该节点的 Pod 列表，旧列表里消失的 Pod 不再计数；节点数、Pod 总数与拓扑域数超限分别返回 ErrNodeLimit、ErrPodLimit、ErrDomainLimit。
4. 域计数只统计标签匹配约束选择器的 Pod，未匹配的 Pod 不得进入任何域的计数；没有拓扑标签的节点不构成域，也不参与偏斜计算。
5. 同一 Pod 标识在任一时刻只能归属一个节点、只计入一个域，重复观察时按最新归属迁移，不能两个域都算。
6. maxSkew 是放置候选 Pod 之后最大域与最小域的差值；候选 Pod 匹配选择器时只给它落点所在的域加一。
7. minDomains 为零时最小域取已观测域中的最小计数；已观测域数少于 minDomains 时最小域按零处理，不能因为域数不足就直接判定可调度。
8. 硬约束在放置后偏斜超过 maxSkew 时 Feasible 返回 false、Score 返回 ErrUnschedulable；软约束不拦截，只按偏斜从低到高给出分数。
9. 多约束同时存在时逐条计算，硬约束任一不满足即不可调度，软约束分数累加；Explain 按约束顺序逐行给出名称、域、计数、偏斜、上限与模式。
10. Rebalance 对每个已观测节点按放置后的偏斜与节点名排出建议顺序，偏斜相同按名称升序，无法满足硬约束的节点不进入结果。
11. 未设置约束时 Score、Feasible、Rebalance 均返回 ErrNoConstraints；未知节点返回 ErrNodeUnknown；节点缺少约束所需的拓扑标签返回 ErrMissingTopologyKey。
12. 快照保存约束、节点、Pod、各约束的域计数与版本；恢复时按 Pod 重算计数并与快照比对，不一致返回 ErrSnapshotInconsistent，载荷损坏返回 ErrBadSnapshot。

硬性约束：观察与评分可并发进行，评分只读取最近一次完整观察结果，不得看到半个节点的 Pod 列表；快照必须原子读取，恢复要么全成要么全不成；节点数、Pod 数、约束数与拓扑域数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发观察与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
