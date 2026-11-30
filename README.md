# batch53-go-app-server-01 / aggregate_event_store

模块路径：`gsb/batch53-go-app-server-01`
包名：`task`
实现文件：`aggregate_event_store.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server-01` 导入实现）

## 题面

订单中心的事件流在高峰期出现两套版本：客服看到订单已改地址，仓库却按旧地址发货。复盘发现，同一聚合的两次写入几乎同时到达时，后到的写入没有比对期望版本就直接落库，事件序号出现跳号和重复；另一次是客户端超时重发，同一条命令被写了两遍，补偿逻辑据此多退了一笔款。问题落在模块 gsb/batch53-go-app-server-01 的 aggregate_event_store.go，包名 task，类型 AggregateEventStore，负责按聚合维护事件流、快照与命令记录。

关键方法签名保持如下：

NewAggregateEventStore(cfg EventStoreConfig) *AggregateEventStore
CreateStream(aggregateID string) error
Append(aggregateID, commandID string, expectedVersion int, events []Event) (int, error)
EventsAfter(aggregateID string, version int) ([]Event, error)
StreamVersion(aggregateID string) (int, bool)
Streams() []string
SaveSnapshot(aggregateID string, atVersion int) (Snapshot, error)
LoadSnapshot(aggregateID string) (Snapshot, bool)
Truncate(aggregateID string, upToVersion int) (int, error)
Replay(aggregateID string) ([]Event, error)
Export() ([]byte, error)
Restore(data []byte) error
Stats() StoreStats

需要修好的行为：

1. 聚合标识为空白时创建流返回 ErrInvalidAggregateID；同一标识重复创建返回 ErrStreamExists；新流版本为零且没有事件。
2. 追加必须携带期望版本，只有与当前版本一致才写入；版本不一致返回 ErrVersionConflict，本次事件一条都不落库，版本保持不变；改用正确版本后可继续追加，成功时返回写入后的流版本。
3. 事件版本从一号开始连续递增，不许跳号或重复；每条事件写入后带上所属聚合标识与分配到的版本。
4. 空批次返回 ErrAppendEmpty；单次追加条数超过配置上限返回 ErrAppendBatchTooLarge；两种情况都不改变流版本。
5. 单流事件数达到上限后追加返回 ErrStreamCapacity，已经写入的事件全部保留；保留流数达到上限后创建新流返回 ErrStreamLimit。
6. 保存快照记录流版本与被包含的事件，但不改变流版本；读取快照返回最近一次保存的内容，没有快照时报告不存在。
7. 快照数达到上限后，新的聚合再保存快照返回 ErrSnapshotLimit，已有快照不受影响。
8. 重放先取快照事件，再按版本升序接上快照之后的保留事件，结果连续且有序；不存在快照时从第一条事件开始。
9. 导出内容要能完整描述流、版本、事件、快照与命令记录；恢复后流版本、事件顺序与快照都保持，事件统计一致。
10. 载荷损坏时恢复返回 ErrBadStoreSnapshot，当前存储保持原样，已有流仍可正常读写。
11. 同一命令标识重复追加返回首次提交的版本，不重复写事件，版本不变。
12. 快照版本高于流版本时保存被拒绝，流保持不变；截断只删除已被快照覆盖的事件，未覆盖的事件必须保留。

硬性约束：同一聚合的追加判定与写入必须在同一临界区完成，八路并发携带同一期望版本时只能有一路成功，其余返回版本冲突且不留下事件；快照与恢复必须整体生效，恢复不得让任何流版本回退；单流事件数、单次追加条数、快照数与保留流数都是硬上限，不能靠无限追加绕过。

验收：在模块目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发追加与恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
