# batch53-go-infra-sre-03 / log_shedding_governor

模块路径：`gsb/batch53-go-infra-sre-03`
包名：`task`
实现文件：`log_shedding_governor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre-03` 导入实现）

## 题面

月初扩容后，日志入口开始整批整批地丢：审计同事发现某租户的登录审计日志一条都没进，隔壁租户的调试日志却把共享余量吃光；运维把额度调低后，当天已经入库的日志被回头重算，账目上出现负数；有人把同一批日志重投了三次，用量被扣了三遍；跨过周期边界的一批旧日志还在占新周期的额度。复盘发现，接收和丢弃没有按整批决策，优先级只写在配置里没有落到入口，周期切换与回差恢复也各写各的。问题落在模块 gsb/batch53-go-infra-sre-03 的 log_shedding_governor.go，包名为 task，类型 LogSheddingGovernor，测试经 gsb/batch53-go-infra-sre-03 导入。

关键方法签名保持如下：

NewLogSheddingGovernor(cfg GovernorConfig) *LogSheddingGovernor
RegisterTenant(tenant string, q TenantQuota) error
SetQuota(tenant string, q TenantQuota) error
SubmitBatch(tenant, batchID, cycle string, seq int64, p Priority, lines int) (BatchDecision, error)
Admit(tenant string, p Priority, lines int) (bool, error)
RegisterDrop(tenant, batchID, reason string, lines int) error
SetPriority(tenant, batchID string, p Priority) error
Usage(tenant string) (Usage, error)
ResetCycle(tenant, cycleID string) error
State(tenant string) (TenantState, error)
Drops(tenant string) []DropRecord
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 登记租户要校验名称、额度与数量：名称空白返回 ErrInvalidTenant，额度非正返回 ErrInvalidQuota，重复登记返回 ErrTenantExists，超过租户上限返回 ErrTenantLimit；登记后落在默认周期，状态为正常接收。
2. 调整额度只影响后续批次：未知租户返回 ErrTenantNotFound，非正额度返回 ErrInvalidQuota；下调后查询里同时看到新上限与原有用量，已接收批次不回滚。
3. 提交批次要校验租户存在、批标识非空、周期标识非空、条数为正且在单批上限内、优先级合法、序号为正，依次返回 ErrTenantNotFound、ErrInvalidBatch、ErrInvalidCycle、ErrInvalidBatchSize、ErrInvalidPriority、ErrInvalidSeq；被拒绝的请求不计入任何计数。
4. 用量先扣自身额度，自身不足的缺口才用共享余量，自身额度用尽后转入限流状态，决策要分别写出自身与共享各扣多少。
5. 整批只能全收或全拒：共享余量覆盖不了缺口时整批拒绝，自身额度不扣，丢弃计数等于该批条数，状态进入丢弃。
6. 审计与错误级别可以使用共享中的保留部分，警告与信息只能使用保留之外的部分；共享余量吃紧时先丢最低级别，高优先级批次仍要能接收。
7. 同一批标识重复提交返回首次决策，不重复扣额度，也不改变已有计数。
8. 周期按新标识推进：重置后自身用量与本租户共享占用清零，重复当前周期标识返回 ErrCycleUnchanged，空白周期返回 ErrInvalidCycle；旧周期迟到的批次只记迟到计数，不占新周期额度。
9. 丢弃状态在下一次周期重置后进入恢复中，恢复中只接收审计与错误级别，低优先级批次返回 ErrRecovering；连续接收达到配置数量后回到正常，恢复中被拒的批次不扣额度。
10. 调整优先级只改已记录批次的标注，未知批次返回 ErrBatchNotFound，非法级别返回 ErrInvalidPriority，用量与计数不变。
11. 登记外部丢弃要校验批标识、原因与条数，分别返回 ErrInvalidBatch、ErrReasonRequired、ErrInvalidBatchSize；丢弃计数累加，丢弃记录有上限，用满后返回 ErrDropRecordLimit 并保留已有记录。
12. 快照要包含额度、周期、用量、计数、状态与丢弃记录；恢复后计数与状态不回退，已丢弃批次不得重新计入接收，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一租户的批次按序号串行扣减，序号不大于已受理序号的批次返回 ErrStaleSeq；不同租户之间互不阻塞，一个租户的积压不得拖慢其他租户；共享余量不得超卖；快照必须原子读取，恢复要么全成要么全不成；单批条数、租户额度、租户数、丢弃记录数都是硬上限，不能靠追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发批次与周期切换请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
