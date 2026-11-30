# batch53-go-safety-net2-01 / sip_transaction_guard

模块路径：`gsb/batch53-go-safety-net2-01`
包名：`task`
实现文件：`sip_transaction_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-net2-01` 导入实现）

## 题面

值班室凌晨接到一批 SIP 呼叫投诉：同一路呼叫在链路抖动后被重复计费，另一路在运营商分叉接听时把后一个接听方的应答贴到了前一个事务上，还有一路用户已经听到忙音，取消请求却仍被当成有效指令。问题集中在模块 gsb/batch53-go-safety-net2-01 的 sip_transaction_guard.go，包名为 task，类型 SipTransactionGuard，测试经 gsb/batch53-go-safety-net2-01 导入。该类型负责按分支标识、方法、呼叫标识与从标签把请求和响应归入客户端或服务端事务，并维护事务从已创建、尝试中、已确认到已完成或已终止的生命周期。

关键方法保持如下签名：
NewSipTransactionGuard(limits Limits) *SipTransactionGuard
SetNow(now time.Time)
Begin(listener string, spec RequestSpec) (BeginOutcome, error)
Respond(listener string, spec ResponseSpec) (ResponseOutcome, error)
Ack(listener string, key TransactionKey, toTag string) error
Cancel(listener string, key TransactionKey, reason string) (CancelOutcome, error)
Lookup(listener string, key TransactionKey) (TransactionInfo, bool)
PendingResponses(listener string, key TransactionKey) (int, error)
List(listener string) []TransactionInfo
Reap(listener string) int
Stats() GuardStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1、监听地址为空，或事务键的分支标识、方法、呼叫标识、从标签任一为空时，登记与应答都必须拒绝并返回对应错误，不得建立半条事务。
2、服务端事务登记后处于尝试中，客户端事务登记后处于已创建；两者创建时都进入重传阶段，创建时间取当前注入时钟。
3、每个监听地址的并发事务数受硬上限约束，只统计尚未结束的事务；超限时拒绝新事务，已在途事务的查询、应答与取消不受影响。
4、响应必须按完整事务键匹配；分支标识为空的响应返回 ErrBranchMismatch，事务键不存在返回 ErrTransactionNotFound，两者都不得改动任何事务。
5、临时响应只能出现在已创建或尝试中状态，每个事务的挂起临时响应数受硬上限约束，超限返回 ErrPendingResponseCapacity 且计数不增长。
6、最终响应把临时响应清空，非成功类进入已确认并等待确认，成功类直接进入已完成；响应码不在合法范围时返回 ErrInvalidResponse。
7、确认只对已确认且属于非成功类最终响应的事务生效，处理后事务进入已完成；成功类最终响应不接受确认，重复确认返回 ErrAckUnexpected。
8、取消必须带原因，空白原因返回 ErrInvalidCancel；最终响应之前取消生效并让事务进入已终止，最终响应之后取消返回 ErrCancelTooLate。
9、已结束的事务由回收操作按监听地址清理并返回条数，清理后查询不到；列表按创建顺序返回该监听地址的事务，统计要给出总数、各状态数量、挂起响应总数与监听地址数。
10、同一事务的重复请求要复用原事务并重发上一条响应，业务处理只发生一次，不能因为链路重传再建一条记录。
11、分叉场景中同一请求的多个最终响应要归入同一事务并只保留一个结论，其余分叉记录按监听地址收口，不能串到别的事务。
12、取消与最终响应几乎同时到达时，按先进入临界区的一方裁决，另一方得到与当前状态一致的结果，不得出现既终止又确认的记录。

硬性约束：登记、应答、确认、取消与回收必须在同一临界区内完成，同一监听地址的并发操作不得突破事务上限或挂起响应上限；快照必须原子读取，恢复要么全成要么全不成，重启后事务状态与重传阶段不得丢失；事务上限与挂起响应上限都是硬边界，不能靠追加记录绕过。

验收：在包目录执行 go test ./...，仓库自带的十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记、分叉响应与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
