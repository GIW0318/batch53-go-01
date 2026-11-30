# batch53-go-game-dev2-02 / treaty_ledger

模块路径：`gsb/batch53-go-game-dev2-02`
包名：`task`
实现文件：`treaty_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev2-02` 导入实现）

## 题面

停战条约签署后的第二天，两家公会同时在边境开战，双方都拿着自己那份盖章文本；另一边，一份刚被反提案修改过的互不侵犯条约在只有一方签字时就进了生效列表，冷却与声望扣减完全对不上账。外交值班同学翻遍记录也说不清哪份条约真正生效、哪一方该受罚。问题集中在模块 gsb/batch53-go-game-dev2-02 的 treaty_ledger.go，包名 task，类型 TreatyLedger，这属于缺陷修复。

关键方法签名保持如下：
NewTreatyLedger(maxActive int, cooldown time.Duration, penalty int) *TreatyLedger
Propose(from, to string, kind TreatyKind, terms Terms, now time.Time) (TreatyID, error)
Counter(treatyID string, guild string, terms Terms, now time.Time) error
Ratify(treatyID, guild string, signer string, now time.Time) error
Activate(treatyID string, now time.Time) error
Renew(treatyID string, now time.Time) error
Break(treatyID, guild string, now time.Time) error
Expire(now time.Time) ([]TreatyID, error)
Status(guild string) ([]Treaty, error)
CanDeclareWar(a, b string, now time.Time) (bool, Reason, error)
Exhaustion(guild string) (int, error)
Reputation(guild string) (int, error)
RecordViolation(treatyID, guild string, now time.Time) error
Dissolve(guild string, now time.Time) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 提案双方为空或相同返回 ErrInvalidParty，未知条约类型返回 ErrInvalidKind，条款时长为非正或资源为负返回 ErrInvalidTerms；同一对公会同一类型已有待签、已签或生效记录时返回 ErrDuplicateTreaty，反向提案同样算重复。
2. 签署必须由提案方先签、受邀方后签，抢签返回 ErrOutOfOrder；非当事公会返回 ErrNotParty，同一公会重复签署返回 ErrAlreadySigned，签署人空白返回 ErrInvalidArgument，条约不存在返回 ErrTreatyNotFound。
3. 双方签署完成后才能激活，未完成双签激活返回 ErrNotRatified；激活写入生效时刻与到期时刻，到期为生效加条款时长；重复激活返回 ErrInvalidState。
4. 每个公会同时生效的条约数设上限，达到上限时激活整笔拒绝并返回 ErrActiveLimit，已生效条约不受影响。
5. 反提案只允许在生效前由当事公会提出，非当事方返回 ErrNotParty，已生效返回 ErrInvalidState；反提案替换条款并清空签署进度，双方需重新签署才能激活。
6. 续签只对生效条约开放，在原到期时间上延长一个条款周期；对未生效或已终止条约续签返回 ErrInvalidState。
7. 主动破约只对生效条约开放，非当事方返回 ErrNotParty，未生效返回 ErrInvalidState；破约方按惩罚值扣声望，另一方不变，条约转为 broken，双方自终止时刻进入冷却。
8. 到期由 Expire 统一结算：把到期时刻不晚于当前时刻的生效条约转为 expired，按标识升序返回本次编号；重复调用返回空列表，不重复扣罚也不延长冷却。
9. 冷却期内 CanDeclareWar 返回不可宣战并给出冷却原因，存在生效条约时给出生效条约原因，两者都不成立时返回可宣战与空原因；双方相同返回 ErrInvalidParty，冷却结束后恢复可宣战。
10. Status 返回与该公会相关的全部条约并按标识升序；Exhaustion 返回因生效或冷却而不能宣战的对手数量；Reputation 返回声望余额。
11. 快照保存条约、条款、签署进度、冷却与声望；恢复后未生效条约不能凭空补齐签署，冷却与声望保持快照时点数值；载荷损坏返回 ErrBadSnapshot 且不改动现有台账。
12. 停战冷却与宣战判定在同一秒到达时，以条约终止的生效时刻为准，宣战判定返回不可宣战而不是报错丢弃；反提案前的签署记录只作留痕，不计入新条款的签署数；对方先违约后另一方退出条约不承担破约惩罚，冷却仍自退出时刻起算。

硬性约束：同一对公会的提案、签署与破约按公会对串行，并发签署不得产生双份生效条约；生效条约数、冷却与声望是硬状态，不得因并发重复扣减或跳过；快照原子读取，恢复要么全成要么全不成；签署与激活具备幂等性，重复提交只返回状态错误，不累加计数。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发签署与重启恢复请自行构造场景核验，只做本地实现，测试经 gsb/batch53-go-game-dev2-02 导入实现。

## 运行方式

在包目录执行：

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./... -count=1
```

题目要求 `go test ./...` 的十五个用例全部通过；不要修改 `tests/` 下的用例、不要跳过、不要按固定输入写死结果。
