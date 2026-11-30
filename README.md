# batch53-go-infra-cloud2-03 / nodepool_skew_gate

模块路径：`gsb/batch53-go-infra-cloud2-03`
包名：`task`
实现文件：`nodepool_skew_gate.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud2-03` 导入实现）

## 题面

节点池升级连续两次出事故：第一次控制面刚升到新小版本，节点池被一次性推到更远的版本，节点与 API 服务器的版本差拉大到一个不受支持的区间；第二次有两个批次同时开跑，前一批验证失败后后一批仍在继续，部分节点重启后重新注册又被算成新节点，批次提前判定完成；回滚时还把节点退到了上一个计划之前的版本。问题落在模块 gsb/batch53-go-infra-cloud2-03 的 nodepool_skew_gate.go，包名为 task，类型 NodePoolSkewGate，测试经 gsb/batch53-go-infra-cloud2-03 导入。

关键方法签名保持如下：

NewNodePoolSkewGate(cfg GateConfig) *NodePoolSkewGate
SetControlPlane(version string) error
ControlPlane() string
RegisterPool(spec PoolSpec) error
Pool(name string) (PoolStatus, bool)
RegisterNode(pool, nodeID, version string) error
Plan(pool, targetVersion string, maxUnavailable, maxSkew int) (PlanStatus, error)
StartBatch(planID string) (int, error)
ReportNode(planID, nodeID, version string) error
Verify(planID string) error
Rollback(planID string) error
Status(planID string) (PlanStatus, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 版本串必须由主、次、修订三段数字组成，非法串返回 ErrInvalidVersion；控制面与节点池比较只看这三段，输出统一规范形态。
2. 池名为空白、版本非法、节点列表为空或节点标识重复返回 ErrInvalidPool；同名池重复注册返回 ErrPoolExists，节点标识不得跨池重复。
3. 计划的目标版本不得高于控制面，否则返回 ErrControlPlaneBehind；目标与池当前版本相同或最大不可用数小于一返回 ErrInvalidPlan。
4. 目标次版本与当前次版本之差只能为零或一，跨两个及以上小版本或降级返回 ErrCrossMinorUpgrade；同一小版本只允许修订号上升。
5. 目标与控制面的次版本偏差不得超过本次计划声明的上限，超过返回 ErrSkewExceeded；上限本身也不得超过配置允许的最大偏差，计划上限传零时取配置上限。偏差刚好等于上限时允许继续升级，但这种状态下禁止再向该池登记新节点。
6. 批次按最大不可用数把池内节点按标识排序后切块，最后一批可不足额；批次数超过上限返回 ErrBatchLimit，节点数超过上限返回 ErrNodeLimit。
7. 同一池同一时间只允许一个未结束的计划，已有计划时再规划返回 ErrPlanActive；计划状态只有已规划、进行中、已完成、已暂停、已回滚五种。
8. StartBatch 严格按批次号推进，只有上一批验证通过才能开下一批；上一批仍在运行返回 ErrBatchIncomplete，计划已暂停返回 ErrVerifyFailed，未知计划返回 ErrPlanNotFound。
9. ReportNode 只接受当前运行批次内的节点，节点不属于该批返回 ErrNodeNotInBatch，未知节点返回 ErrNodeUnknown；同一节点多次上报只更新版本，不改变批次成员，重启重新注册仍归原批次。
10. Verify 在当前批次所有节点都上报目标版本时置该批为已验证，最后一批通过后计划完成并把池版本提交为目标版本；任一节点版本不符则整批失败、计划暂停并返回 ErrVerifyFailed。
11. Rollback 只把池与节点退回到计划开始时记录的版本，不跨越更早的计划；重复回滚返回 ErrRollbackBeyondPlan，未知计划返回 ErrPlanNotFound。控制面单独回退不会带动节点池，需要重新规划新批次。
12. 快照保存控制面版本、池、节点版本、批次状态与当前批次；恢复后未完成的计划可继续推进，载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：同一池同一时间只能有一个批次在跑，批次推进与节点上报以批次号为界，乱序上报不得推进计划；回滚边界固定在计划开始版本；快照必须原子读取，恢复要么全成要么全不成，重启后批次状态与节点版本继续有效；节点数与批次数是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
