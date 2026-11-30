# batch53-go-game-dev-01 / downed_rescue_board

模块路径：`gsb/batch53-go-game-dev-01`
包名：`task`
实现文件：`downed_rescue_board.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev-01` 导入实现）

## 题面


周五晚高峰，合作副本里两名队友同时扑向倒地的坦克，一人看到救援读条已经走满，另一人只看到一半，最后坦克既没有被救起，也没有进入淘汰，团灭后复盘发现救援会话的主救归属和进度在并发请求下各说各话。问题集中在模块 gsb/batch53-go-game-dev-01 的 downed_rescue_board.go，核心类型 DownedRescueBoard，负责倒地状态、救援会话、流血倒计时与尸体拾取窗口。

公开接口保持如下：NewDownedRescueBoard(cfg RescueConfig) (*DownedRescueBoard, error)；RegisterPlayer(id string, maxHP int, rescueSkill int64) error；KnockDown(playerID string, at int64) (DownedInfo, error)；BeginRescue(targetID, rescuerID string, at int64) (RescueSession, error)；AdvanceRescue(targetID, rescuerID string, ticks int64) (RescueProgress, error)；InterruptRescue(targetID, reason string) (RescueSession, error)；Revive(targetID string) (ReviveResult, error)；Eliminate(targetID string, at int64) (DownedInfo, error)；TickBleedout(now int64) ([]string, error)；ClaimPickup(targetID string, at int64) (PickupResult, error)；Query(playerID string) (DownedInfo, error)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：

1. 只有 active 玩家能被击倒；击倒后状态为 downed、倒地次数加一，重复击倒返回 ErrInvalidState，已淘汰目标击倒返回 ErrEliminated，未知玩家返回 ErrUnknownPlayer。
2. 每场倒地次数达到上限后再击倒返回 ErrDownLimit，不得静默改成淘汰，也不得继续累加计数。
3. 第一个 BeginRescue 占据主救位，后来者只作辅助；非倒地目标发起救援返回 ErrNotDowned，同时救援人数受上限约束，超出的请求返回 ErrRescueFull，同一救援者重复加入不重复计数。
4. 只有主救能推进进度，辅助调用 AdvanceRescue 返回 ErrNotPrimary，推进次数非正返回 ErrInvalidTicks，会话不存在返回 ErrNoRescue；进度按主救技能系数与每名辅助的固定加成累计，达到所需进度后封顶并把 Completed 置真。
5. 所需进度未满时 Revive 返回 ErrRescueIncomplete，目标保持 downed；进度满后 Revive 返回结果并把目标恢复 active、生命值回到上限，同时清空会话。
6. 流血倒计时按 TickBleedout 的当前时刻结算，击倒时流血剩余时间重置为配置值，到期目标自动淘汰并返回排序后的标识列表；未到期目标不得提前淘汰。
7. 倒地目标被两名救援者同时救起时只允许产生一份复苏结果，后到的复苏请求返回 ErrAlreadyRevived，而不是再次加血或再次计数。
8. 救援者掉线或切换场景后主救位立即释放，已积累进度按规则回退，后续救援从释放后的进度继续，不能永久挂起。
9. 倒地救援窗口与尸体拾取窗口分别计时，倒地窗口结束后不能再救，拾取窗口外领取返回 ErrPickupExpired，重复领取返回 ErrPickupClaimed，非淘汰目标领取返回 ErrInvalidState，不能用静默成功掩盖。
10. 玩家或救援者为空白、生命上限非正、救援技能非正、配置字段非正都返回对应错误；被拒绝的请求不得改动任何状态。
11. 快照覆盖玩家状态、倒地次数、流血与拾取剩余时间、救援会话、主救与辅助名单；恢复失败返回 ErrBadSnapshot 且当前面板不变。
12. 并发发起救援、推进与查询必须原子，同一目标只能有一个主救，任何观察者不得看到主救为空但辅助已满的中间态。

硬约束：倒地、救援会话与淘汰结算必须在同一临界区完成，并发救援时主救归属、进度与复苏结果只能有一份；快照必须原子读取，恢复要么全成要么全不成，重启后倒地次数、主救位与拾取窗口不得丢失；每次击倒、每次救援加入和每次推进都要幂等或按序号去重，重复请求不得二次计数；每场倒地次数、同时救援人数、所需进度与拾取窗口都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发救援与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
