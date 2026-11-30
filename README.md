# batch53-go-app-server-05 / shard_ring_router

模块路径：`gsb/batch53-go-app-server-05`
包名：`task`
实现文件：`shard_ring_router.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server-05` 导入实现）

## 题面

分片集群扩容后，一批订单在旧节点和新节点上都查不到，另有一批键在迁移窗口里被路由到两个节点，读写结果互相打架。复盘发现，扩容时环版本还没提交就把新归属写进了路由表，迁移只做了一半；还有一次运维把某节点的容量调小，迁移计划仍把大量分片往这个满载节点上塞。问题落在模块 gsb/batch53-go-app-server-05 的 shard_ring_router.go，包名 task，类型 ShardRingRouter，负责按环版本维护键归属与迁移进度。

关键方法签名保持如下：

NewShardRingRouter(cfg RingConfig) *ShardRingRouter
AddNode(id string, capacity int) (int, error)
RemoveNode(id string) error
Owner(key string) (string, error)
OwnerAt(key string, version int) (string, error)
RingVersion() int
PlanMigration() (MigrationPlan, error)
RunBatch(planID string, batch int) (MigrationBatch, error)
CommitRing() (int, error)
NodeLoad(nodeID string) (NodeLoadInfo, bool)
Nodes() []Node
SetCapacity(nodeID string, capacity int) error
SetVirtualNodes(nodeID string, count int) error
Export() ([]byte, error)
Restore(data []byte) error
Stats() RingStats

需要修好的行为：

1. 节点标识为空白返回 ErrInvalidNodeID；容量小于一返回 ErrInvalidCapacity；重复加入返回 ErrNodeExists；节点数达到上限返回 ErrNodeLimit，现有环保持不变。
2. 节点加入时按配置分配固定数量的虚拟节点并返回该数量，未提交前处于预热态；加入后不能再改虚拟节点数，调整返回 ErrVirtualNodesFixed，未知节点返回 ErrNodeNotFound。
3. 同一环版本上每个键只能有一个归属节点，同一键重复查询得到同一节点；只有至少一个节点就绪时才能提交首个环版本。
4. 加入节点只把该节点应负责的分片从原节点迁走，其他分片的归属保持不变；移除节点只迁走该节点的分片，其余分片不动，提交后该节点状态为已移除、负载为零且仍可查询。
5. 路由固定在已提交的环版本上，未提交的加入或移除不参与路由；按指定版本查询时未知版本返回 ErrUnknownRingVersion。
6. 没有待提交变更时生成迁移计划返回 ErrNoPendingChange；计划面向待提交的下一环版本，按批次组织且批次序号从零开始，批次序号越界返回 ErrInvalidBatch，计划标识不存在返回 ErrPlanNotFound。
7. 迁移未全部完成时提交返回 ErrMigrationIncomplete；全部批次执行完后提交成功，环版本加一并切换到新归属，节点状态转为活跃。
8. 迁移计划要跳过已经满载的节点，即使哈希落点指向它，也不能把新分片压上去；满载判定按节点当前拥有的分片数与容量比较。
9. 调低节点容量不迁出已有分片，只阻止新分片进入；容量小于一返回 ErrInvalidCapacity，未知节点返回 ErrNodeNotFound。
10. 节点负载返回该节点在活跃版本上拥有的分片数、容量与状态；统计返回环版本、节点数、分片数与迁移计数。
11. 导出要保留环版本、节点、分片归属与迁移进度；恢复后已提交版本与归属保持一致，恢复版本低于当前版本返回 ErrRingVersionRegression，载荷损坏返回 ErrBadRingSnapshot。
12. 迁移批次未提交前路由仍固定在旧环版本，新旧归属不混用；重复执行同一迁移批次幂等，不重复搬移已迁移的分片。

硬性约束：同一环版本的加入、移除与提交必须串行判定，并发查询在提交前后只能看到完整的旧环或完整的新环，不能看到半张归属表；迁移必须按批次推进，批次完成前不得切换版本；节点数、单节点虚拟节点数、迁移批次数与待迁移分片数都是硬上限，达到上限时拒绝加入新节点并保留现有环。

验收：在模块目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发查询与环切换请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
