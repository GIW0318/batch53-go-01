# batch53-go-game-dev-05 / match_conduct_board

模块路径：`gsb/batch53-go-game-dev-05`
包名：`task`
实现文件：`match_conduct_board.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev-05` 导入实现）

## 题面


杯赛八强战打到读秒，主队一次快攻上篮后记分牌多出两分，裁判席却只看到一次普通犯规；终场哨响后教练组要求改分，工作人员又发现同一名球员的第二次警告没有触发罚下，弃权判负的比分也和录像对不上。问题集中在模块 gsb/batch53-go-game-dev-05 的 match_conduct_board.go，核心类型 MatchConductBoard，负责比赛时钟、比分、犯规累计、换人、暂停、弃权与结果冻结。

公开接口保持如下：NewMatchConductBoard(cfg MatchConfig) (*MatchConductBoard, error)；StartMatch(matchID string, home, away []string) error；AdvanceClock(seconds int64) error；Clock() MatchClock；ReportScore(team string, points, at int) (Scoreboard, error)；Score() Scoreboard；ReportFoul(report FoulReport) (FoulState, error)；Card(report CardReport) (CardState, error)；Substitute(team, outPlayer, inPlayer string, at int) error；SetDeadBall(dead bool) error；SetIntermission(on bool) error；Timeout(team string, at int) error；Finish() (MatchResult, error)；Abandon(team, reason string, at int) (MatchResult, error)；FreezeResult() (MatchResult, error)；Query() MatchView；Events(afterSeq int64) ([]MatchEvent, error)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：

1. 比赛时长、名单上限、换人次数、暂停次数、事件上限与罚下阈值必须为正；非法配置返回 ErrInvalidConfig。
2. 开赛只接受非空比赛号、非空且无重复的双方名单，单队人数不得超过上限；空白比赛号、空名单、重复球员、超员分别返回 ErrEmptyMatchID、ErrInvalidRoster、ErrDuplicatePlayer、ErrRosterLimit，重复开赛返回 ErrAlreadyStarted。
3. 比赛状态按 scheduled、live、intermission、completed、abandoned 推进，只有 live 接受得分、犯规与暂停；状态不符返回 ErrWrongState。
4. 时钟只能前进，不能回拨或越过全场时长；回拨返回 ErrClockBackwards，越过返回 ErrClockOverrun，得分事件时间早于上一事件或晚于当前时钟都返回 ErrClockBackwards。
5. 单次得分只接受一到三分，非主客队返回 ErrUnknownTeam，比分随事件序号记录；比赛进入 completed 后只允许追加纪律记录，不允许改比分或撤销已生效的罚下。
6. 犯规按球员累计，名单外球员返回 ErrUnknownPlayer，达到配置阈值自动罚下并登记下一场停赛；已罚下球员再次犯规返回 ErrPlayerEjected。
7. 黄牌累计与直接红牌都要能罚下球员并登记下一场停赛，非法牌型返回 ErrInvalidCard；同一球员第二次警告触发罚下时，追加停赛只登记到下一场，不影响当前比赛结果。
8. 换人只允许在死球或中场进行，换出球员必须在当前名单，换入球员不得已在名单中，换人保持原位置且次数受上限约束；球未死返回 ErrBallInPlay，换人超额返回 ErrSubLimit。
9. 暂停按队伍计数并受上限约束；中场休息停止时钟，期间不得得分或推进时钟。
10. 结束比赛按当前比分判定胜负并冻结结果快照；冻结后再次调用保持幂等，不得产生第二份结果。
11. 弃权判负按当前比分与剩余时间规则结算，尚未开始的比赛不得产生比分；弃权原因空白返回 ErrReasonRequired。
12. 事件序号从一起连续递增，开赛、得分、犯规、换人、暂停、结束、弃权与冻结都写入同一事件序列，可按游标重放，游标为负返回 ErrInvalidSeq；并发得分与时钟推进必须原子，快照覆盖事件、比分、犯规、换人、暂停与冻结标记，恢复失败返回 ErrBadSnapshot 且当前比赛不变。

硬约束：得分、犯规、换人、暂停与时钟推进必须在同一临界区完成，任何查询都不能看到比分已加、事件未落序的半场状态；快照必须原子读取，恢复要么全成要么全不成，重启后事件序号、比分、犯规累计、换人次数与冻结标记不得丢失；事件按序号严格递增且可重放，重复上报不得二次计分；名单人数、换人次数、暂停次数、单场事件条数与比赛时长都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发得分与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
