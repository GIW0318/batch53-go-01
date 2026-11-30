# batch53-go-data-analysis2-03

- 模块路径：gsb/batch53-go-data-analysis2-03
- 包名：task
- 实现文件：partition_pruning_planner.go
- 测试目录：tests/test_partition_pruning_planner_test.go

## 题面

账单汇总凌晨跑了六个小时，执行计划显示按天分区的表被整表扫描；同一天另一个省区的查询把早已清空的分区也读了；统计任务补跑之后，新注册的分区仍然被当成没有数据跳过，月末报表少了一个区的数据。值班同学比对执行计划与分区清单后确认，问题分别出在谓词下推、空分区判定与统计时点三处，分区里的明细本身是完整的。落点在模块 gsb/batch53-go-data-analysis2-03 的 partition_pruning_planner.go，类型 PartitionPruningPlanner，负责把查询谓词落到分区集合上。

模块对外至少提供以下入口：NewPartitionPruningPlanner(cfg PlannerConfig) *PartitionPruningPlanner、RegisterTable(table TableSpec) error、AddPartition(table string, part Partition) error、Prune(table string, predicate Predicate) (Plan, error)、Explain(table string, predicate Predicate) ([]string, error)、InvalidateStats(table string) error、RefreshStats(table string, stats Stats) error、Tables() []string、Partitions(table string) ([]Partition, error)、Snapshot() ([]byte, error) 与 Restore(data []byte) error。

边界与口径如下：
1. 表在注册时声明分区列与覆盖域；分区区间左闭右开，必须落在覆盖域内，越界分区拒绝。
2. 同一表的分区编号唯一，分区之间不得重叠；分区清单必须完整覆盖覆盖域，出现缺口时不能静默少扫。
3. 统计过期或分区清单有缺口时返回保守全表计划并标记 fallback，不允许静默返回部分分区。
4. 谓词按列区间、等值、IN 与 AND/OR 组合下推；OR 取并集、AND 取交集，不能把 OR 当 AND。
5. 空分区不参与扫描，即使谓词命中该分区也不读；空分区仍然属于覆盖域，不按缺口处理。
6. 谓词列必须是表内已声明列，未知列拒绝；IN 列表为空、区间下界不小于上界、AND/OR 子项少于两个都视为非法谓词。
7. 表数、单表分区数与谓词项数都有上限，超限整次操作拒绝，不部分生效。
8. 注册分区与裁剪并发时，裁剪只能读取最近一次完整的分区清单，不得看到半成品目录。
9. 快照保存表、分区、统计与代数；恢复后清单不一致要拒绝，不能沿用旧清单。
10. 裁剪结果的扫描清单与跳过清单都按分区编号升序；Explain 为每个分区输出一行说明，顺序一致，包含该分区被扫描或跳过的依据。
11. 统计只能为已注册的表刷新；未注册表、重复分区编号与非法统计都要拒绝。
12. 同一份快照在相同统计与清单下恢复后，裁剪结果必须与恢复前一致。

并发与恢复要求：分区清单的读取必须基于一个完整视图，注册分区与裁剪并发时不能看到写了一半的目录；快照恢复失败时账本保持原状，不能留下半套表或半套统计。裁剪计划一旦走保守路径，必须覆盖覆盖域内的全部分区，Explain 的说明要能直接对照分区清单逐条复核。实现只使用标准库。验收：go test ./... 的 15 条用例必须全部通过，不得修改或跳过用例、不得按固定输入写死结果；并发与重启自行验证。

## 运行

```
go test ./... -count=1
```
