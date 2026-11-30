# batch53-go-safety-other-03

## 题面

一家在线零售商的隐私门户上线后，客服和法务连续接到投诉：用户提交删除请求后，系统在身份还没核验时就把请求分进了处理队列，外包团队照着清单删了数据；另一位用户先提交访问请求，隔天又提交一次，系统生成了两张工单，两位同事各处理一半，交付内容互相矛盾；还有一位用户的可携带请求只交付了一部分，经办人直接点成已完成，未交付的第三方数据没有任何说明。请补齐模块 gsb/batch53-go-safety-other-03 的 subject_request_router.go，类型为 SubjectRequestRouter，把受理、身份核验、分类路由、延期和部分履行做成一条可追踪的请求流水线。

需要落地的公开能力：NewSubjectRequestRouter(RouterConfig) *SubjectRequestRouter；Submit(SubjectRequest) (SubmitResult, error)；VerifyIdentity(requestID string, passed bool, method string) error；AssignQueue(requestID string) (string, error)；RequestExtension(requestID string, until time.Time, reason string) error；RecordFulfillment(requestID string, item FulfillmentItem) error；CloseRequest(requestID string, at time.Time) error；Status(requestID string) (SubjectRequest, bool)；OverdueRequests(now time.Time) ([]string, error)；Snapshot() ([]byte, error) 与 Restore([]byte) error。

边界与故障口径如下：

1. 请求类型只允许 access、correction、erasure、portability；主体号去空白后非空、受理时点非零，否则返回 ErrInvalidRequest；请求数超过 MaxRequests 返回 ErrRequestLimit；条目数与快照大小上限配置为 0 表示不启用。
2. 截止日由受理时点加 SLA 天数确定，配置未填时用 30 天；新请求状态为 received，尚未核验也未入队。
3. 身份未核验的请求不得分配队列、不得记录履行，相关调用返回 ErrIdentityRequired；核验必须带核验方式，方式为空返回 ErrInvalidVerification；核验通过但尚未分配队列时记录履行返回 ErrRequestState，分配队列后状态为 in_progress。
4. 身份核验失败后请求进入 rejected 态，不能留在待履行队列里，也不能再被分配队列或记录履行。
5. 同一主体、同一类型且尚未关闭的请求重复提交时合并到原请求，返回原请求号并累加关联次数，不新增请求条数；不同类型或已关闭的请求另开新单。
6. 延期次数上限为 MaxExtensions，未配置时按一次处理，必须给出非空理由且新截止晚于原截止；理由为空返回 ErrExtensionReason，时间不合法返回 ErrInvalidExtension，超过上限返回 ErrExtensionLimit。
7. 部分履行按条目逐项记录：条目名非空，已交付条目直接记录，未交付条目必须写依据；条目不合法返回 ErrInvalidItem，条目数超过 MaxItemsPerRequest 返回 ErrItemLimit。
8. 关闭请求时存在未交付条目则状态为 partially_fulfilled，不得记为 completed；没有任何已交付条目时拒绝关闭并返回 ErrNothingFulfilled。
9. 涉及第三人数据的条目不得直接交付，只能列为未交付并写明依据，整单按部分履行收口。
10. 逾期清单只列未关闭、未被拒绝且已过截止日的请求，按截止日升序；快照导出请求、核验、队列、延期与条目，恢复后一致，快照超过 MaxSnapshotBytes 返回 ErrSnapshotTooLarge，损坏载荷返回 ErrBadSnapshot。

硬约束：同一主体的重复提交与关闭可能并发到达，同一请求只能有一个最终状态；进程重启后凭快照恢复，恢复前后的请求状态、核验结果、队列归属和履行条目必须逐项一致；请求数、单请求条目数、延期次数和快照大小都是硬上限，超限一律报错，不得静默覆盖已有记录。

验收口径：go test ./... 的 15 条用例必须全部通过，测试文件不得改动、不得跳过、不得按固定输入写死返回值；重复提交、部分履行和重启恢复要自行构造场景验证；只做本地实现。

## 模块信息

- 模块路径：`gsb/batch53-go-safety-other-03`
- 包名：`task`
- 源文件：`subject_request_router.go`
- 测试文件：`tests/test_subject_request_router_test.go`

## 运行方式

在模块根目录执行：

```bash
go test ./...
```
