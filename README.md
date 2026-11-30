# batch53-go-app-server2-01 / read_after_write_router

模块路径：`gsb/batch53-go-app-server2-01`
包名：`task`
实现文件：`read_after_write_router.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server2-01` 导入实现）

## 题面

周五晚高峰，订单查询接口出现两种互相矛盾的投诉：一部分用户刚改完收货地址，刷新详情页却还是旧地址，客服只能让他们反复刷新；另一部分用户被告知请求已转到只读副本，但副本落后主库好几秒，报表里出现倒退的金额。运维同时发现，某台副本被回滚过一次快照后仍在接读流量，而故障切换之后，新主库上的读请求还在拿切换前的水位做判断。问题落在模块 gsb/batch53-go-app-server2-01 的 read_after_write_router.go，包名为 task，需要把 ReadAfterWriteRouter 修好，让每个会话的写后读都有明确的水位依据，路由决策也能解释。

对外接口保持：
NewReadAfterWriteRouter(cfg RouterConfig) *ReadAfterWriteRouter
RecordWrite(session string, lsn uint64) error
RouteRead(session string) (RouteDecision, error)
ReportReplica(name string, lsn uint64, healthy bool) error
SessionState(session string) (SessionInfo, error)
Replicas() []ReplicaInfo
Failover(primary string) error
Stats() RouterStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要守住的行为与边界：
1. 会话为空、位点为零的写上报直接拒绝，分别返回 ErrInvalidSession 与 ErrInvalidLSN；被拒绝的上报不建会话、不占名额。
2. 会话写水位只增不减：同一位点重复上报按幂等成功，低于当前水位的上报返回 ErrStaleWatermark 且水位保持原值。
3. 会话数、副本数与等待队列长度都是硬上限，达到上限后新会话或新副本分别返回 ErrSessionCapacity 与 ErrReplicaCapacity，等待队列满则不再排队。
4. 会话有水位且存在水位不低于它的健康副本时走副本，多个副本同时满足时选水位最高者，水位相同按副本名升序，决策里写出所用副本与水位。
5. 会话从未写过、没有水位时按默认策略走主库，不得假设任一副本已经同步到该会话。
6. 没有任何已登记副本时直接走主库；有副本但全部落后时进入等待，决策写明落后副本与等待原因，同一会话的等待只记一次。
7. 副本追平后，等待中的读要释放并改走该副本，释放数量计入统计，不重复计等待。
8. 副本上报的水位低于它上一次上报时，视为该副本不可用：上报返回错误并从路由集合摘除，它名下等待中的读立即转主库，不再继续等待。
9. 副本健康标记为假时同样不参与路由，但保留登记；重新上报到满足条件后可再次入选。
10. 故障切换后，切换前的会话水位全部失效，旧水位不得再参与判断，后续写重新建立水位，切换次数递增。
11. 同一会话的写与读按会话串行，跨会话不得互相阻塞；决策与统计在并发下不能出现半更新。
12. 快照保存会话水位与副本登记，恢复后仍按原水位路由，失效副本不得重新参与；载荷损坏返回 ErrBadSnapshot，且不得清空现有状态。

硬约束：会话水位、副本登记与统计共用同一临界区，并发读写只能看到完整旧状态或完整新状态；进程重启后从快照恢复，已摘除的副本与失效水位不得复活；会话数、副本数、等待队列都是硬边界，超限拒绝而不是覆盖或裁剪。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发路由与快照恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./...
```
