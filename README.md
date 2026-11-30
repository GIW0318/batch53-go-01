# batch53-go-app-server-02 / two_phase_commit_coordinator

模块路径：`gsb/batch53-go-app-server-02`
包名：`task`
实现文件：`two_phase_commit_coordinator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server-02` 导入实现）

## 题面

跨行转账在月末结算时出现一半成功一半失败的账：付款方已扣款，收款方迟迟不到账，隔天又有一笔在两家参与方都记了账。复盘发现，协调者在决定还没落盘时就向参与方下发了提交，进程重启后自己也不记得当初的决定；另一次是提交阶段某家参与方超时，协调者把整单改判成回滚，已经提交的那家无法退回。问题落在模块 gsb/batch53-go-app-server-02 的 two_phase_commit_coordinator.go，包名 task，类型 TwoPhaseCommitCoordinator，负责全局事务的投票、决定与参与者确认。

关键方法签名保持如下：

NewTwoPhaseCommitCoordinator(cfg CoordinatorConfig) *TwoPhaseCommitCoordinator
SetNow(now time.Time)
Begin(txID string) error
Enlist(txID, participant string) error
Prepare(txID string) ([]string, error)
Vote(txID, participant string, approve bool, at time.Time) error
Commit(txID string) (Decision, error)
Abort(txID string) (Decision, error)
Acknowledge(txID, participant string) error
Expire(txID string) (Decision, error)
ParticipantFailed(txID, participant, reason string) error
Resolve(txID string) (Decision, bool)
Status(txID string) (TransactionStatus, bool)
Export() ([]byte, error)
Restore(data []byte) error
Stats() CoordinatorStats

需要修好的行为：

1. 事务标识为空白返回 ErrInvalidTxID；重复开启返回 ErrTxExists；新事务处于初始化态，没有参与者，也没有决定。
2. 未决事务数达到上限时开启新事务返回 ErrPendingLimit；事务日志条数达到上限时返回 ErrJournalLimit；两种情况都不影响已有事务。
3. 只有初始化态可以登记参与者，其他状态返回 ErrInvalidState；参与者为空白返回 ErrInvalidParticipant，重复登记返回 ErrParticipantExists，参与者数达到上限返回 ErrParticipantLimit。
4. 没有参与者时下发准备返回 ErrNoParticipants，事务仍停留在初始化态；准备一次后返回按登记顺序排列的参与者名单，状态进入准备中。
5. 重复下发准备按参与者幂等，返回同一份名单，派发计数不翻倍，也不产生新的日志条目。
6. 投票只接受已登记参与者，未知参与者返回 ErrUnknownParticipant；同一参与者的有效票以最后一次为准，投票记录数达到上限后继续投票返回 ErrVoteRecordLimit，有效票保持不变。
7. 全部参与者投出赞成票后事务进入已准备；仍有参与者未投票时提交返回 ErrVotesPending，不产生决定。
8. 全部赞成时提交记录提交决定并进入提交中；任一参与者投反对票时，提交记录回滚决定并直接完成，两种决定都只产生一次。
9. 重复提交返回同一决定，不再产生新的决定记录；已有提交决定的事务再次要求回滚返回 ErrDecisionFinal，决定不得被改写。
10. 参与者确认只在提交中态接受，未知参与者返回 ErrUnknownParticipant；全部参与者确认后事务完成，重复确认不重复计数。
11. 准备超时后，对未决事务执行到期处理会记录回滚决定并完成；未到期的处理返回空决定且不改状态；重复处理不再产生决定。
12. 提交阶段个别参与者报错时事务进入结果未知并保留原提交决定，不允许反向改判；未持久化决定前不得下发提交，恢复后已决定事务保持原决定，未决事务不得凭本地状态自行推进。

硬性约束：最终决定必须先写入事务日志再对外可见，同一事务的决定只能产生一次；参与者恢复时只能通过最终决定查询决定去向，不能根据本地记录自行提交或回滚；未决事务数、参与者数、单参与者投票记录数与日志条数都是硬上限，达到上限时拒绝新事务并保留现有事务。

验收：在模块目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
