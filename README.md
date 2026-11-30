# batch53-go-safety-other2-03

模块路径：`gsb/batch53-go-safety-other2-03`
包名：`task`
实现文件：`legal_request_gate.go`

## 题面


某地警方持搜查令调取一起诈骗案的数据，交付包里混进了三条不在批准时间范围内的记录；另一路请求在授权过期两周后仍被放行，同一请求编号重复提交时又生成了第二份交付包。复核还发现，请求只批了邮箱字段，交付包里却带着手机号和住址。问题落在模块 gsb/batch53-go-safety-other2-03 的 legal_request_gate.go，需要把 LegalRequestGate 修好，让受理、核验、审批、范围解析和最小化交付都能追溯到请求编号。对外接口保持：NewLegalRequestGate(RequestGateConfig) *LegalRequestGate、SetNow(time.Time)、AcceptRequest(spec RequestSpec) (Request, error)、VerifyAuthorization(requestID string) (Verification, error)、Approve(requestID, approver string) (Request, error)、ResolveScope(requestID string) (Scope, error)、SubmitDelivery(requestID string, records []Record) (Package, error)、Deliver(requestID string) (Receipt, error)、RequestNotification(requestID string, at time.Time) (Notification, error)、WithdrawNotification(requestID, reason string) error、Stats(requestID string) (RequestStats, error)、Requests() int、Snapshot() ([]byte, error) 与 Restore([]byte) error。

请求状态为 accepted、verified、approved、delivered、rejected；交付包状态为 prepared、delivered。法务复核要求每一步都按请求编号留痕，运营与法务看到同一份记录。错误至少包含 ErrInvalidRequest、ErrRequestNotFound、ErrDuplicateRequest、ErrInvalidAuthority、ErrInvalidLegalBasis、ErrInvalidJurisdiction、ErrInvalidTimeRange、ErrAuthorizationExpired、ErrNotVerified、ErrNotApproved、ErrAlreadyApproved、ErrAlreadyDelivered、ErrScopeTooLarge、ErrPackageTooLarge、ErrOutOfScope、ErrGagged、ErrNoPackage、ErrBadSnapshot。

需要守住的行为与边界：
1. 请求编号、机关、法律依据、法域为空都必须拒绝；开始时间不早于结束时间按 ErrInvalidTimeRange 拒绝。
2. 同一编号重复提交按请求编号去重，内容一致返回 Duplicate=true 且不新增记录；内容冲突返回 ErrDuplicateRequest。
3. 标识数与时间跨度分别设上限，超限在受理或范围解析阶段返回 ErrScopeTooLarge，已受理或已批准状态保持不变。
4. 核验时机关、法律依据、法域不在允许清单内分别报错；授权到期返回 ErrAuthorizationExpired。
5. 未核验的请求不能审批；审批人为空返回 ErrInvalidApprover；已批准或已交付再次审批返回 ErrAlreadyApproved。
6. 超出标识范围或时间范围的记录不得进入交付包，整包退回 ErrOutOfScope，不保留半份交付。
7. 同一标识匹配到多个自然人、无法唯一确定主体时按 ErrAmbiguousSubject 拒绝，不得自行猜测。
8. 交付只保留请求列明的字段，未列明字段必须在构造交付载荷时丢弃，而不是只在前端隐藏。
9. 交付包条数受上限约束，超限返回 ErrPackageTooLarge 且整次拒绝，不生成半份交付包；同一请求只能交付一次，重复交付返回 ErrAlreadyDelivered。
10. 禁言期内不得发出通知；禁言到期后的补发与撤回要分别留痕，不得把撤回当成未发送。
11. 不同法域分别提出的重叠请求各自留痕，不得合并成一次审批或一个交付包。
12. 快照要还原审批状态、范围与交付包，恢复后可以继续交付且计数一致。

硬约束：同一请求的核验、审批与交付必须按请求编号串行，审批只能产生一个赢家；进程重启后从快照恢复，已批准范围、交付包与回执不得丢失，已交付请求不能二次交付；标识数、时间跨度与交付包条数都受硬上限约束，超限拒绝而不是截断。快照损坏时返回 ErrBadSnapshot，不得清空现有状态。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发审批与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./... -count=1
```

## 目录说明

- `legal_request_gate.go`：包 `task`，导出 `LegalRequestGate` 及相关类型、错误码。
- `tests/test_legal_request_gate_test.go`：15 条可见用例，包 `task`，通过 `impl "gsb/batch53-go-safety-other2-03"` 引用实现。
