# batch53-go-game-dev2-01 / transfer_window_ledger

模块路径：`gsb/batch53-go-game-dev2-01`
包名：`task`
实现文件：`transfer_window_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev2-01` 导入实现）

## 题面

转会窗口开启后的第三天，联盟纪律组收到两份互相矛盾的注册记录：一名球员在同一赛季同时出现在两家俱乐部名单里，两家都声称注册在先。同一周，某俱乐部在窗口关闭当晚连续提交七份报价，系统全部接收，次日却没有审批记录；另一支球队薪资总额早已越过上限，系统仍完成注册，把后面三笔正常签约拖进拒绝状态。问题集中在模块 gsb/batch53-go-game-dev2-01 的 transfer_window_ledger.go，包名 task，类型 TransferLedger，这属于缺陷修复。

关键方法签名保持如下：
NewTransferLedger(rosterLimit int, salaryLimit int64) *TransferLedger
OpenWindow(season string, start, end time.Time) error
Window() (TransferWindow, error)
Submit(club, player string, terms Terms, now time.Time) (OfferID, error)
Withdraw(offerID string, now time.Time) error
Approve(offerID string, approver string, now time.Time) error
Register(offerID string, now time.Time) error
Loan(offerID string, toClub string, until time.Time) error
Recall(loanID string, now time.Time) error
Release(contractID string, now time.Time) error
Roster(club string) ([]Contract, error)
Cap(club string) (CapState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 开窗前校验赛季与时间区间：赛季为空白返回 ErrInvalidArgument，起始时间不早于结束时间返回 ErrInvalidWindow；被拒绝的开窗不得覆盖已经生效的窗口。未开窗时 Window 返回零值窗口且 Open 为假。
2. 窗口未开启、当前时刻早于起始或晚于结束时提交报价一律返回 ErrWindowClosed，被拒报价不占名额也不计薪资；窗口内提交成功返回非空报价编号。
3. 撤回只允许在注册之前且报价仍待审核，重复撤回或对已注册报价撤回返回 ErrNotWithdrawable，报价不存在返回 ErrOfferNotFound；已撤回的报价再注册返回 ErrNotApproved。
4. 审核只接受待审核报价，审批人空白返回 ErrInvalidArgument，重复审核或对已撤回报价审核返回 ErrInvalidState；窗口关闭后仍可完成已提交报价的审核与注册，但不再接受新报价。
5. 注册只接受已审核报价，未审核直接注册返回 ErrNotApproved，重复注册返回 ErrInvalidState，报价不存在返回 ErrOfferNotFound；注册成功后合同状态为 registered，并进入所属俱乐部的一线队名单与薪资占用。
6. 同一球员同一赛季只能有一份有效注册，第二份返回 ErrDuplicatePlayer，且不得改动双方名额、薪资与合同列表。
7. 名额或薪资不足时整笔拒绝，分别返回 ErrRosterFull 与 ErrSalaryCapExceeded；拒绝后名额、薪资、合同列表保持原样，不允许部分注册。
8. 终止合同释放对应名额与薪资，重复终止返回 ErrInvalidState，合同不存在返回 ErrContractNotFound；租借只对已注册合同开放，租借后原俱乐部名单中该合同状态为 loaned 并记录租借对象与归还时间，未注册合同发起租借返回 ErrInvalidState。
9. Roster 只列出生效中的合同并按球员标识升序；Cap 给出名额、薪资与剩余量，已终止或已到期合同不计入，统计以俱乐部为单位独立核算。
10. 快照保存窗口、报价、合同、租借关系与名额薪资上限；恢复到用不同上限构造的实例后，名额与余额仍与快照时点一致；载荷损坏返回 ErrBadSnapshot 且不改动现有台账。
11. 窗口最后一天以联盟服务器时区归档，跨时区提交的报价不因本地日期已过而被拒。
12. 自由球员在窗口外签约不占一线队名额，但仍计入薪资上限；租借提前召回时，目标俱乐部按已过天数结算应承担的薪资，剩余部分释放回原俱乐部。

硬性约束：对球员与俱乐部两个维度分别加锁，同一球员的并发注册只能成功一次，同一俱乐部的并发注册不得让名额或薪资被突破；被拒绝的写操作必须无副作用；快照必须原子读取，恢复要么全成要么全不成；名额与薪资上限是硬顶，不得靠部分占用绕过。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发注册与重启恢复请自行构造场景核验，只做本地实现，测试经 gsb/batch53-go-game-dev2-01 导入实现。

## 运行方式

在包目录执行：

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./... -count=1
```

题目要求 `go test ./...` 的十五个用例全部通过；不要修改 `tests/` 下的用例、不要跳过、不要按固定输入写死结果。
