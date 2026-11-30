# batch53-go-game-dev-03 / encounter_pacing_director

模块路径：`gsb/batch53-go-game-dev-03`
包名：`task`
实现文件：`encounter_pacing_director.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev-03` 导入实现）

## 题面


新团本开放首周，固定队在同一段遭遇战里被来回换档：前一分钟刚降难度，下一分钟又因为一次倒地升回去，战斗音乐和技能提示跟着抖，队员说像在坐过山车。问题集中在模块 gsb/batch53-go-game-dev-03 的 encounter_pacing_director.go，核心类型 EncounterPacingDirector，负责把死亡、倒地、输出与治疗缺口、机制失败和剩余时间合成滑动窗口，再按阈值、滞回与冷却决定难度档位。

公开接口保持如下：NewEncounterPacingDirector(cfg PacingConfig) (*EncounterPacingDirector, error)；BeginEncounter(encounterID string, members []string) error；ReportEvent(event PacingEvent) error；SetNow(now int64) error；Window() WindowSummary；Tier() int；Adjust() (TierChange, error)；Freeze() error；Reset(encounterID string, members []string) error；PartyChanged(members []string) error；Explain() Explanation；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：

1. 窗口长度、阈值序列、滞回带、冷却、调整次数与事件上限必须合法，阈值必须严格升序；非法配置返回 ErrInvalidConfig，比赛号空白、队员为空或重复、重复开始分别返回 ErrInvalidEncounter、ErrNoMembers、ErrDuplicateMember、ErrAlreadyStarted。
2. ReportEvent 只接受已经开始且未冻结的遭遇战，事件种类不得空白、上报者必须属于当前队伍、时间不得为负；未知成员返回 ErrUnknownMember，非法事件返回 ErrInvalidEvent。
3. 窗口只统计当前时刻往前一个窗口长度内的事件，超出窗口的样本不参与分数与计数；SetNow 不得回拨，回拨返回 ErrClockBackwards。
4. 窗口分数按当前队伍人数归一化，死亡、倒地、机制失败与治疗缺口分别计入聚合计数；事件条数达到上限后继续上报返回 ErrWindowFull。
5. 档位只在分数越过上阈值并留出滞回带后升一档，跌破下阈值并留出滞回带后降一档；阈值附近的小幅抖动不得换档。
6. 每次换档后进入冷却，冷却内即使条件满足也只返回建议档位，不实际换档。
7. 同一场遭遇战达到调整次数上限后，即使表现继续恶化也只记录建议，不实际换档。
8. 队伍人数变化只重算权重，不把已经发生的机制失败与死亡从窗口里抹掉。
9. Freeze 锁定当前档位并拒绝后续上报与调整；Reset 清空窗口、冷却、调整次数与冻结标记，改用新队伍重新开始。
10. Explain 只返回聚合后的窗口指标与触发原因，不暴露逐事件明细。
11. 快照保留窗口样本、档位、冷却截止时刻、调整次数与冻结标记；恢复失败返回 ErrBadSnapshot 且当前遭遇战不变。
12. 并发上报与档位读取必须原子，任何读取都不得看到半个事件或未提交的档位。

硬约束：上报、窗口聚合与换档判定必须在同一临界区完成，同一场遭遇战只能有一个生效档位；快照必须原子读取，恢复要么全成要么全不成，重启后窗口样本、冷却与调整次数不得丢失；同一事件不得重复计入，调整与重置要按顺序生效；阈值档位、窗口长度、冷却时长、单场调整次数与事件条数都是硬上限，不能靠无限追加上报绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与档位读取请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
