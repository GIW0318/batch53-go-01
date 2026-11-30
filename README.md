# batch53-go-infra-sre-01 / release_verdict_evaluator

模块路径：`gsb/batch53-go-infra-sre-01`
包名：`task`
实现文件：`release_verdict_evaluator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre-01` 导入实现）

## 题面

周五的发布评审会上，值班同学把两条曲线投上大屏：核心成功率一路上扬，支付失败告警却在同一时段连成一片；发布负责人只看成功率就点了全量，十分钟后只能紧急回滚。复盘有几件事：基线和试验两组的样本混在一起统计，护栏指标从没进过裁决，观察窗口没结束就有人提交放量结论，同一用户从多个入口重复上报把样本撑大，裁决落库后还有人补样本。问题落在模块 gsb/batch53-go-infra-sre-01 的 release_verdict_evaluator.go，包名为 task，类型 ReleaseVerdictEvaluator，测试经 gsb/batch53-go-infra-sre-01 导入。

关键方法签名保持如下：

NewReleaseVerdictEvaluator(cfg EvaluatorConfig) *ReleaseVerdictEvaluator
SetNow(now time.Time)
BeginEvaluation(release string, w ObservationWindow) (Evaluation, error)
ConfigureMetric(release string, spec MetricSpec) error
RecordSample(release string, s Sample) error
Sufficiency(release string) (Sufficiency, error)
SubmitVerdict(release string, requested DecisionAction) (Verdict, error)
RevokeEvaluation(release, reason string) error
Verdict(release string) (Verdict, bool)
Guardrails(release string) ([]GuardrailStatus, error)
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 开始评估要校验发布标识与观察窗口：标识空白返回 ErrInvalidRelease，窗口结束不晚于开始返回 ErrInvalidWindow；同一发布已有评估时再次开始返回 ErrEvaluationExists，拒绝的请求不留评估。
2. 指标配置要求名称非空、方向只能是越大越好或越小越好、最小样本量至少为一；护栏指标还要给出下界小于上界，违者返回 ErrInvalidMetric；同名指标重复配置返回 ErrMetricExists，超过单评估指标上限返回 ErrMetricLimit。
3. 样本只能记到已配置的指标上：指标未配置返回 ErrUnknownMetric，组别不是基线或试验返回 ErrInvalidGroup，数值为 NaN 或无穷、单元标识空白返回 ErrInvalidSample；被拒绝的样本不计入任何计数。
4. 每组样本数有硬上限，达到后新样本返回 ErrSampleLimit，已接受的样本不受影响。
5. 样本充分性按指标给出两组已接受条数、所需条数与是否达标，两组分开计数，不得互相顶替；窗口未走完或任一指标任一组不够，整体不算就绪并报样本不足；全部达标时状态回到采样中。
6. 提交裁决前必须满足窗口已结束、每个指标两组都达到最小样本量，否则返回 ErrSamplesInsufficient 且不产生结论。
7. 请求放量时按两组已接受样本的平均水平比较，方向只决定越大越好还是越小越好；任一主指标在试验组比基线差，整次请求被拒绝并返回 ErrMetricRegressed，评估保持采样；请求回退不受主指标影响，达标即落回退。
8. 试验组任一条护栏采样越出声明的上下界即视为护栏越界；此时即使主指标更好，裁决也只能是回退。
9. 裁决一旦写入就是唯一终局：再次提交任何动作返回 ErrVerdictFinal，动作、时间和护栏越界清单不得改写；裁决后的评估不能再配置指标。
10. 删除评估要给出非空原因，空白返回 ErrReasonRequired；只允许删除尚未裁决的评估，删除后可重新开始。
11. 单评估指标数、单组样本数、保留评估数都是硬上限；保留评估数用满时新的开始请求返回 ErrEvaluationLimit，已有评估与其裁决原样保留。
12. 快照要包含评估、指标配置、样本与裁决；恢复后已裁决评估仍是已裁决，计数与终局动作一致，载荷损坏返回 ErrBadSnapshot 且不破坏台账。

硬性约束：同一实验单元在同一指标同一组内重复上报只计第一次，迟到样本不得改变已提交的裁决；同一发布的并发登记与裁决提交必须串行化，只能有一次裁决成功；窗口未完整结束前不得给出放量结论；快照原子读取，恢复要么全成要么全不成；三项上限硬顶，不能靠追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
