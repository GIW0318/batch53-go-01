# batch53-go-infra-sre2-03 / cost_anomaly_attributor

模块路径：`gsb/batch53-go-infra-sre2-03`
包名：`task`
实现文件：`cost_anomaly_attributor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre2-03` 导入实现）

## 题面

月初成本周报出来时，财务发现云账单比上月多出一大截，但按服务摊开以后每个服务都只多了几个百分点，谁也说不清多出来的钱去了哪里；另一个账期刚上线新的计价表，所有服务的单价整体上调，系统却按单个服务逐条报了十几条异常，把真正的问题淹没了；还有一次只是某个批处理在单周期多跑了一次，第二天就自动升级成确认异常，值班同学被误报叫醒。问题定位在模块 gsb/batch53-go-infra-sre2-03 的 cost_anomaly_attributor.go，包名 task，类型 CostAnomalyAttributor，请修好分段检测与归因这条链路。

关键方法签名保持如下：

NewCostAnomalyAttributor(cfg AttributorConfig) *CostAnomalyAttributor
Ingest(seriesID string, period int64, amount int64, labels map[string]string) error
Evaluate(period int64) ([]CostEvent, error)
Confirm(seriesID string) (CostEvent, error)
Attribute(seriesID string, period int64, splits []CostSplit) (Attribution, error)
Suppress(period int64, reason string) error
Resolve(seriesID string, period int64, reason string) error
Event(seriesID string, period int64) (CostEvent, bool)
Events() []CostEvent
Stats() CostStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 基线只取当前账期之前、窗口内的历史账期，绝不把当前账期算进去；历史账期不足一个完整窗口时该序列不参与评估。
2. 只有实际金额越过基线带宽上限或下限才产生异常事件，疑似事件要记下基线、实际值、异常增量与连续越界次数。
3. 一次性尖峰只能停留在疑似；连续越界达到要求周期数后，Confirm 才把最新疑似事件转为确认，未达到要求返回 ErrNotConfirmed。
4. 归因把异常增量拆到服务与标签，拆分金额之和不得超过异常总量，超出返回 ErrOverAttribution。
5. 无法归属的余额单独记在 Unallocated，不得摊回已归属的服务；归属金额与未归属金额之和必须等于异常总量。
6. 共享成本只在一个维度计入，不得在服务与标签两个维度重复累加；重复分摊要按一次计入。
7. 全局价格调整覆盖的账期走 Suppress，Evaluate 不得逐个服务报异常，但原始记录要保留下来供事后复核。
8. 已确认事件可以 Resolve 关闭并写明原因，关闭后不得再被确认或重新打开。
9. 序列数与标签维度都有硬上限，超出分别返回 ErrSeriesLimit 与 ErrTooManyLabels，不得静默丢维度。
10. 事件保留条数有上限，超出后淘汰最旧事件，确认与未归属结果随事件一起淘汰。
11. 同一账期的写入与评估必须串行，同一序列同一账期最多一条事件，并发评估不得产生重复事件。
12. 快照保存基线、事件状态与归因结果，恢复后连续越界次数与未归属金额都延续；快照损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：同一账期的写入与评估在同一临界区完成，评估期间不得读到写了一半的账期数据；快照必须原子读出，恢复要么全成要么全不成；序列数、标签维度、事件保留条数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发写入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径为 `gsb/batch53-go-infra-sre2-03`，根包 `task`，用例位于 `tests/`。
