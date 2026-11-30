# batch53-go-data-analysis-02

模块路径：`gsb/batch53-go-data-analysis-02`
包名：`task`
源文件：`reconciliation_workbench.go`

## 题面

月度对账上线后，财务每天都能看到同一笔差异被重复立案，容差内的几分钱被当成异常，账期关闭后又有流水把旧账期汇总改掉。客服只能手工合并工单，月底还要重新导出一遍流水核对。请修复 gsb/batch53-go-data-analysis-02 的 reconciliation_workbench.go 里的 ReconciliationWorkbench，让账期、匹配运行和差异案件重新一致。

接口签名保持：NewReconciliationWorkbench(cfg WorkbenchConfig) *ReconciliationWorkbench；OpenPeriod(period string) error；Import(period string, side Side, batch int, records []Record) (ImportResult, error)；Match(period string) (MatchResult, error)；ListCases(period string, status CaseStatus) []Case；GetCase(caseID string) (Case, bool)；Assign(caseID, owner string) error；Annotate(caseID, note string) error；Exempt(caseID, reason string) error；CloseCase(caseID string) error；Rerun(period string) (MatchResult, error)；ClosePeriod(period string) error；Summary(period string) (Summary, error)；Pending(period string) int；Snapshot() ([]byte, error)；Restore([]byte) error。

需要同时满足的边界：1. 账期用业务标识表示，名称为空或全空白时拒绝开账期，重复开同一账期返回 ErrPeriodExists。2. 未开账期不能导入，已关闭账期不能再被导入改写，分别返回 ErrUnknownPeriod 与 ErrPeriodClosed。3. 同一账期同一侧面的导入批次序号必须严格递增，乱序批次返回 ErrBatchOutOfOrder，且不写入任何流水。4. 一次匹配中，匹配成功的业务键数与差异案件数之和必须等于两侧业务键的并集。5. 容差按币种最小单位判定，差额落在容差内记为已匹配并保留差额，不生成案件；超出容差才立案；不同币种使用各自的容差，未配置容差的币种按零处理。6. 同一账期同一业务键最多只有一个未关闭案件，重复匹配不得再立一案。7. 案件状态只能是待处理、处理中、已豁免、已关闭，分派处理人把待处理转为处理中，关闭只能从处理中进入已关闭，已豁免与已关闭的案件不再出现在待处理列表里。8. 豁免必须写明原因，原因为空白或超过长度上限时拒绝并保持案件原状态。9. 单批流水数在导入时校验，案件数在匹配时校验；达到上限时整次操作失败并保留现有案件，不做静默淘汰。10. 账期关闭后到达的流水进入下一账期的待处理池，旧账期汇总不变。11. 同一业务键在单侧重复出现时先合并为一条比对记录，重复条数单独计数。12. 豁免案件在重跑后仍保持豁免，不因新批次出现而重新打开。

硬约束：并发导入同一账期时按导入批次序号串行化，后到批次看到的是前一批次完成后的状态；重跑按账期幂等，已完成匹配的键不重复立案，已关闭案件保持关闭；快照要包含账期、运行、案件和容差配置，恢复失败时不得留下半关闭账期。并发、重跑与恢复都要自行验证，恢复后案件编号与状态必须与快照一致。

验收口径：go test ./... 的 15 条用例全部通过；不得修改测试、跳过用例或按固定输入写死返回值；只在本地实现，交付源码、测试输出和简短说明。

## 运行

```bash
go test ./...
```

## 说明

- 只使用 Go 标准库，不引入第三方依赖。
- 测试位于 `tests/test_reconciliation_workbench_test.go`，覆盖主流程与多数边界。
