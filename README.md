# batch53-go-data-analysis-03

模块路径：`gsb/batch53-go-data-analysis-03`
包名：`task`
源文件：`quality_exception_board.go`

## 题面

数据质量平台升级规则版本后，分区检查开始出现互相矛盾的结论：已经换绑到新版本的规则还在用旧版本报异常，留置到期的记录继续阻断数据却没人知道该找谁放行，同一个审批人既申请又审批豁免也能通过。值班同学无法判断分区到底卡在哪个版本，也无法向审计解释放行依据。请修复 gsb/batch53-go-data-analysis-03 的 quality_exception_board.go 里的 QualityExceptionBoard，把规则版本、分区绑定和异常处置重新串起来。

接口签名保持：NewQualityExceptionBoard(cfg BoardConfig) *QualityExceptionBoard；DefineRule(ruleID string) error；PublishVersion(ruleID, version string) error；DisableVersion(ruleID, version string) error；Bind(dataset, partition, ruleID, version string) error；RunCheck(dataset, partition string, records []Record) (CheckResult, error)；Exceptions(dataset, partition string) []Exception；Exception(exceptionID string) (Exception, bool)；Hold(exceptionID, owner string, until time.Time) error；ReleaseHold(exceptionID string) error；RequestExemption(exceptionID, applicant, reason string) error；ApproveExemption(exceptionID, approver string) error；Release(exceptionID, requester, approver string) error；Assign(exceptionID, owner string) error；Expire(now time.Time) int；BoardBlocked(dataset, partition string) (bool, int)；ApprovalBudget() int；RuleVersionStatus(ruleID, version string) (RuleStatus, bool)；Snapshot() ([]byte, error)；Restore([]byte) error。

边界如下。1. 规则名为空或重复时拒绝定义，重复定义返回 ErrRuleExists。2. 同一规则同一时间只有一个启用版本，发布新版本时旧启用版本自动停用。3. 绑定必须指向启用版本；发布新版本后旧版本转为停用，但已存在的绑定仍按原版本执行，直到显式换绑，执行结果必须回填实际使用的规则版本；未绑定的分区执行检查返回 ErrBindingMissing。4. 同一分区同一记录同一规则版本最多一条异常，重复执行只累加命中次数，不新增记录。5. 异常状态只能是新建、留置、已豁免、已放行、已过期；分派处理人只改负责人，不改变状态。6. 留置必须给出负责人和到期时间；解除留置把异常退回新建。7. 留置到期只把异常转为已过期，数据仍保持阻断，必须显式放行或豁免才能继续。8. 放行需要与申请人不同的审批人；豁免要写明原因和适用范围，两类操作都要记录申请人与审批人。9. 同一审批人先申请再审批同一豁免时被拒绝，且不消耗审批名额。10. 分区换绑到新规则版本后，旧版本产生的未关闭异常仍按旧版本追溯，不自动迁移。11. 异常数、留置数和单次检查记录数都有上限，达到上限时本次检查整体失败并保留上一次结果。12. 快照要包含规则、分区绑定和异常状态，恢复后未关闭异常必须仍然阻断。

硬约束：并发执行同一分区时按分区串行，后一次执行看到前一次执行的异常状态；已经豁免或放行的异常不得被重复执行重新打开；审批名额是硬上限，用尽后新的豁免审批整体拒绝。并发、上限与恢复都要自行验证，恢复后申请人、审批人和处理记录不得丢失。

验收口径：go test ./... 的 15 条用例全部通过；不得修改测试、跳过用例或按固定输入写死返回值；只在本地实现，交付源码、测试输出和简短说明。

## 运行

```bash
go test ./...
```

## 说明

- 只使用 Go 标准库，不引入第三方依赖。
- 测试位于 `tests/test_quality_exception_board_test.go`，覆盖主流程与多数边界。
