# batch53-go-safety-other2-05

模块路径：`gsb/batch53-go-safety-other2-05`
包名：`task`
实现文件：`intel_sharing_broker.go`

## 题面


某情报共享圈撤回一条钓鱼基础设施情报后，三家接收方仍能读到旧副本，其中两家在撤回前已经导出过文件；另一条情报同时进入两个共享圈，两个圈子的密级不同，系统按较低一圈的密级发了副本。值班同事还发现，撤回后接收方点了收到回执，平台就把这条副本当成已清除，本地删除确认与回执混在一起。问题落在模块 gsb/batch53-go-safety-other2-05 的 intel_sharing_broker.go，需要把 IntelSharingBroker 修好，让分级、遮蔽、分发、撤回与清除确认都能按情报版本结算。对外接口保持：NewIntelSharingBroker(BrokerConfig) *IntelSharingBroker、SetNow(time.Time)、CreateIntel(spec IntelSpec) (Intel, error)、Classify(intelID string, level Classification) (Intel, error)、AuthorizeCircle(circleID string, maxLevel Classification, recipients []string) error、Distribute(intelID, circleID string, recipients []string) ([]Copy, error)、Retract(intelID, reason string) (RetractResult, error)、ConfirmReceipt(intelID, recipient string, at time.Time) error、ConfirmPurge(intelID, recipient string, at time.Time) error、MarkCopyExported(intelID, recipient string) error、PurgeStatus(intelID string) (PurgeReport, error)、Snapshot() ([]byte, error) 与 Restore([]byte) error。

情报状态为 draft、classified、shared、retracted；分级为 internal、confidential、secret；遮蔽值为 [redacted]。错误至少包含 ErrInvalidIntel、ErrIntelNotFound、ErrDuplicateIntel、ErrInvalidClassification、ErrAlreadyClassified、ErrIntelNotClassified、ErrIntelNotShared、ErrAlreadyRetracted、ErrInvalidCircle、ErrCircleNotFound、ErrRecipientCapacity、ErrRecipientNotAuthorized、ErrClassificationTooHigh、ErrCopyCapacity、ErrCopyNotFound、ErrNotRetracted、ErrAlreadyPurged、ErrInvalidReason、ErrBadSnapshot。

需要守住的行为与边界：
1. 情报编号或标题为空必须拒绝；重复编号返回 ErrDuplicateIntel；分级只接受有效档位，且只能给草稿分级，已分级再次分级返回 ErrAlreadyClassified。
2. 共享圈接收方数达到上限后拒绝新增，原有成员保留，不得整圈清空。
3. 未分级情报不得分发；接收方不在共享圈内返回 ErrRecipientNotAuthorized；情报密级高于共享圈权限返回 ErrClassificationTooHigh。
4. 遮蔽必须作用在交付载荷上：副本里的遮蔽字段只能是 [redacted]，原始情报载荷保持不变，不能只在前端隐藏。
5. 同一接收方同一情报只保留一份副本，重复分发幂等；新增副本数超过上限时整次拒绝，已分发副本保留。
6. 撤回只允许发生在已共享状态；原因为空返回 ErrInvalidReason；已撤回再次撤回返回 ErrAlreadyRetracted。
7. 撤回后所有副本先记为未确认，收到回执不算本地清除；清除确认只能在撤回之后进行，重复确认返回 ErrAlreadyPurged。
8. 同一情报的并发分发与撤回必须串行结算，撤回优先，撤回之后不得再产生新副本。
9. 撤回前已经被接收方导出的副本要单独标记，撤回和清除确认都不能把已导出算作已清除。
10. 同一情报同时属于两个共享圈且两个圈密级不同时，逐圈按各自密级判定，不得借用另一圈的高权限发副本。
11. 撤回后的接收确认与本地清除记录受配置时限约束，超过时限仍未确认的副本单独计入逾期，不得混入已清除。
12. 快照要还原分级、撤回时间与每个副本的确认和清除状态，恢复后继续分发或确认都要与中断前一致。

硬约束：同一情报的分发、撤回、确认与清除按情报版本串行，不能出现撤回后仍写入新副本；进程重启后从快照恢复，撤回时间、导出标记与清除状态不得丢失；共享圈接收方数与单条情报副本数都受硬上限约束，超限拒绝而不是覆盖旧记录。快照损坏时返回 ErrBadSnapshot，不得清空现有状态。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发分发与撤回、重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./... -count=1
```

## 目录说明

- `intel_sharing_broker.go`：包 `task`，导出 `IntelSharingBroker` 及相关类型、错误码。
- `tests/test_intel_sharing_broker_test.go`：15 条可见用例，包 `task`，通过 `impl "gsb/batch53-go-safety-other2-05"` 引用实现。
