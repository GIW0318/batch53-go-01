# batch53-go-data-analysis2-01

- 模块路径：gsb/batch53-go-data-analysis2-01
- 包名：task
- 实现文件：local_day_bucket_ledger.go
- 测试目录：tests/test_local_day_bucket_ledger_test.go

## 题面

门店运营周一核对日报时发现三处对不上：夏令时回拨那天的营收被拆进两个日桶，凌晨的几笔流水跑到前一天；春季跳小时当天又有一小时的交易凭空消失；闭账后补录的更正把已经封账的净额改了两遍。落点在模块 gsb/batch53-go-data-analysis2-01 的 local_day_bucket_ledger.go，类型 LocalDayBucketLedger，负责按门店所在时区的本地日历日归集流水、闭账以及闭账后的追加更正。

模块对外至少提供以下入口：NewLocalDayBucketLedger(cfg LedgerConfig) *LocalDayBucketLedger、RegisterStore(spec StoreSpec) error、Assign(ev Event) (BucketKey, error)、BucketOf(store, day string) (Bucket, error)、CloseDay(store, day string) (CloseResult, error)、Amend(store, day, eventID string, delta int64, reason string) (Amendment, error)、Totals(store, day string) (DayTotals, error)、PendingLate(store string) ([]Event, error)、PendingUnassigned() []Event、Snapshot() ([]byte, error) 与 Restore(data []byte) error。事件携带绝对时刻，日桶以本地日期标识。

边界与口径如下：
1. 流水必须按门店所在时区换算成当地日期后归桶，日期按 2006-01-02 的形式标识；同一门店同一本地日期只有一个日桶，不同门店互不合并。
2. 夏令时回拨产生的重复小时仍属于同一个本地日期，春季跳小时也不得因为本地时刻不存在而丢流水；两种情况下日桶数量与事件计数都必须与输入一致。
3. 事件编号在账本内唯一；重复提交同一编号必须拒绝，且不能重复计入合计。
4. 闭账前日桶接收普通流水；闭账后到达的同日流水不再进入任何合计，转入该门店的迟到队列。
5. 闭账不可逆；对已闭账的日期再次闭账必须拒绝，桶版本只增不减。
6. 闭账后只接受追加更正，每条更正同时保留事件原值、增量、更正后的值与原因；同一事件只允许更正一次。
7. 更正不改变事件计数；日合计要分列毛额、更正累计与净额，净额等于两者相加。
8. 单店同时打开的日桶数与待处理迟到事件条数都设上限，达到上限后新的一天或新到的迟到流水必须被拒绝；不淘汰旧桶、不合并日期，也不静默丢弃已有迟到条目。
9. 门店的时区规则在闭账后更新时，已闭桶沿用开桶时的规则版本，不回改历史数字，只影响之后打开的桶。
10. 事件时刻恰好落在本地零点时归入新的一天；闭账前的边界事件按半开区间判定，不能出现同一条流水两边都算或两边都不算。
11. 未配置时区的门店，其流水进入待补队列，不参与任何日报合计，也不占用已配置门店的日桶。

并发与恢复要求：同一门店同一天的写入、闭账与更正必须串行，闭账与更正并发时以闭账版本判定先后；快照要保存门店规则版本、每个桶的开闭状态、原始事件、更正记录与两个队列，恢复后闭账状态、合计与上限必须与快照一致。账本只使用标准库，在本地完成实现。

验收：go test ./... 的 15 条用例必须全部通过，不得修改或跳过用例、不得按固定输入写死结果；并发与重启自行验证。

## 运行

```
go test ./... -count=1
```
