# batch53-go-data-analysis2-04

- 模块路径：gsb/batch53-go-data-analysis2-04
- 包名：task
- 实现文件：export_snapshot_coordinator.go
- 测试目录：tests/test_export_snapshot_coordinator_test.go

## 题面

跨分片导出在凌晨连续失败两次：第一次分片甲钉在旧版本、分片乙钉在新版本，导出的清单混了两个时点；第二次某个分片的快照在导出中途过期，任务改读新版本，结果和前一天的对不上；调度器重试同一个导出编号，还写了两份输出。运维复核后确认，三个现象分别出在钉版、快照有效期与提交幂等上，源端数据本身没有损坏。落点在模块 gsb/batch53-go-data-analysis2-04 的 export_snapshot_coordinator.go，类型 ExportSnapshotCoordinator，负责导出会话、逻辑版本与各分片读句柄。

模块对外至少提供以下入口：NewExportSnapshotCoordinator(cfg CoordinatorConfig) *ExportSnapshotCoordinator、AdvanceVersion(version int64) error、RegisterShard(id string, version int64, payload []byte) error、ExpireShard(shardID string) error、Begin(exportID string, shards []string) (ExportSession, error)、PinShard(exportID, shardID string) error、ReadShard(exportID, shardID string) (ReadChunk, error)、Commit(exportID string) (Manifest, error)、Abort(exportID string) error、Status(exportID string) (ExportSession, error)、Snapshot() ([]byte, error) 与 Restore(data []byte) error。

边界与口径如下：
1. 导出开始时选定当前逻辑版本，所有请求分片必须钉在同一版本；任一钉版失败整体中止，不能部分成功。
2. 分片快照在导出中途过期时整个导出失败，不允许改读新版本，也不得混用新旧版本。
3. 读句柄在提交或中止前不得释放；未钉版的分片不能读，已读完的分片再次读取必须拒绝。
4. 提交要求所有请求分片都已钉版；提交先写清单再标记完成，清单包含导出编号、版本、按请求顺序排列的分片列表与已读字节。
5. 同一导出编号重复提交只返回原清单，不重复写输出，也不新增清单条数。
6. 提交与中止都是终态；已终态的会话不能再钉版、读取或改变状态，中止后再提交、提交后再中止都要拒绝。
7. 导出开始后新增的分片不进入本次快照，只记录在下一版。
8. 并发导出数、单次导出分片数与单次导出字节数都有上限，超限拒绝，不部分占用名额；反复钉同一分片是幂等操作，同一导出编号再次开始不得创建第二个会话。
9. 快照要保存分片版本、会话状态、钉住列表、读取进度与清单；恢复后未完成会话按原状态续做，已完成会话保留清单。
10. 读取按固定页大小分页，返回起始偏移与是否读完；跨分片的字节累计计入本次导出预算。
11. 中止要释放全部钉住句柄，且不影响其他导出会话。

并发与恢复要求：钉版、读取、中止与提交以会话状态为准，同一会话的状态迁移必须原子；恢复后未完成会话可以继续钉版并提交，已完成会话不得回到进行中。每个分片的读取进度独立记录，清单里的字节总数要能由各分片已读页复算出来。实现只使用标准库。验收：go test ./... 的 15 条用例必须全部通过，不得修改或跳过用例、不得按固定输入写死结果；并发与重启自行验证。

## 运行

```
go test ./... -count=1
```
