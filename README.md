# batch53-go-infra-cloud-01 / ephemeral_storage_evictor

模块路径：`gsb/batch53-go-infra-cloud-01`
包名：`task`
实现文件：`ephemeral_storage_evictor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud-01` 导入实现）

## 题面

凌晨两点，某节点的临时存储水位抬高，值班同学按告警连点三次驱逐，第二天发现同一个工作负载在同一个压力区间里被清了两遍，回收量也记了两次，账本占用比监控少了近一半；另一次重启后，前一天赶走的负载又被算回可用容量，软阈值附近还每分钟来回驱逐，业务方投诉刚被赶走又被赶走。问题落在模块 gsb/batch53-go-infra-cloud-01 的 ephemeral_storage_evictor.go，包名为 task，类型 EphemeralStorageEvictor，测试经 gsb/batch53-go-infra-cloud-01 导入。

关键方法签名保持如下：

NewEphemeralStorageEvictor(cfg EvictorConfig) *EphemeralStorageEvictor
SetNow(now time.Time)
ReportUsage(name, qos string, bytes, seq int64) error
SetThresholds(soft, hard int64) error
Thresholds() Thresholds
Evaluate() (PressureReport, error)
Pressure() (PressureReport, error)
EvictionCandidates() ([]Candidate, error)
Evict(name string) (EvictionResult, error)
RegisterReclaim(name string, bytes int64) error
SetGrace(name string, d time.Duration) error
Workload(name string) (Workload, bool)
Episodes() []EpisodeRecord
ResetPressure() error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 工作负载名为空白、占用字节数为负或服务质量档不在 best_effort、burstable、guaranteed 之内时，整条上报被拒绝，分别返回 ErrInvalidWorkload、ErrInvalidUsage 与 ErrInvalidQoS，账本不新增行。
2. 占用上报按工作负载串行合并，同一工作负载的序号必须严格递增；序号不大于已接受值的迟到上报返回 ErrStaleReport，占用与序号都保持原值。
3. 单节点工作负载数达到上限后，新工作负载的上报返回 ErrLimitExceeded 并丢弃，已有工作负载的更新仍接受。
4. 软阈值必须为正且严格小于硬阈值，否则返回 ErrInvalidThreshold 并保留原阈值。
5. 占用严格大于硬阈值判定硬压力，严格大于软阈值且不超过硬阈值判定软压力，正好等于阈值不算越线。
6. 软压力候选只包含 best_effort 与 burstable 两档，按 best_effort 在前、同档内占用从大到小、占用相同按名称升序排列；guaranteed 档只在硬压力下进入候选，软压力下即使没有更低档也不驱逐它。
7. 硬压力候选覆盖三档，仍按 best_effort、burstable、guaranteed 的顺序排列，同档内规则与软压力一致。
8. 驱逐前检查宽限期：当前时间未过宽限期时返回 Deferred 为真、Evicted 为假且不改动占用；宽限期结束后同一工作负载才可被真正驱逐。
9. 同一工作负载在一次压力区间内最多被驱逐一次，重复进入候选只保留首次；驱逐产生的回收量必须从占用账本中扣减，驱逐之后迟到的旧占用上报不得把它加回来。
10. 对从未被驱逐的工作负载登记回收量返回 ErrNotEvicted，对不存在的工作负载返回 ErrUnknownWorkload；回收量必须为正数且不得超过该工作负载当前占用，否则返回 ErrInvalidReclaim。
11. 占用回落到软阈值以下时先进入恢复中，必须在下一个采样点仍不高于软阈值才回到正常；恢复中再次越过软阈值则回到软压力，区间编号继续沿用。
12. 快照包含占用账本、阈值、当前压力区间与已驱逐集合；载荷损坏返回 ErrBadSnapshot 且不破坏当前账本，恢复后阈值与占用按快照生效，重置只结束当前区间并清空已驱逐集合，不动账本。

硬性约束：上报合并、压力采样与驱逐判定必须在节点级临界区完成，并发上报不得丢失、串序或让总占用与账本不一致；快照必须原子读取，恢复要么全成要么全不成，重启后已驱逐集合与压力区间不得丢失；单节点负载数、候选队列长度与压力区间记录数都是硬上限，负载数满时拒绝新工作负载并保留旧账本，候选超限时按排序截断，区间记录满时淘汰最旧记录，不能靠无限追加绕过；宽限期与阈值回差不能被并发驱逐绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报、压力回差与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch53-go-infra-cloud-01
go test ./...
```
