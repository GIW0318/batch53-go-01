# batch53-go-game-dev-04 / wanted_level_tracker

模块路径：`gsb/batch53-go-game-dev-04`
包名：`task`
实现文件：`wanted_level_tracker.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev-04` 导入实现）

## 题面


赛季中段，同一名玩家在两个辖区连续作案，旧辖区只留下一条模糊的疑似记录，新辖区却直接顶到最高通缉档；逮捕时围观群众也来领赏，重复报案的同一名目击者拿了两份，客服核对证据时发现同一条罪行被拆成了多条。问题集中在模块 gsb/batch53-go-game-dev-04 的 wanted_level_tracker.go，核心类型 WantedLevelTracker，负责目击者视线、罪行合并、辖区通缉等级、衰减与赏金结算。

公开接口保持如下：NewWantedLevelTracker(cfg WantedConfig) (*WantedLevelTracker, error)；RegisterPlayer(playerID string) error；MarkDead(playerID string) error；RegisterWitness(w Witness) error；ReportCrime(report CrimeReport) (WantedState, error)；MergeIncident(playerID, jurisdiction, fromID, intoID string) (Incident, error)；WantedLevel(playerID, jurisdiction string) (int, error)；Decay(now int64) ([]DecayResult, error)；Arrest(playerID, jurisdiction string) (ArrestResult, error)；Surrender(playerID, jurisdiction string) (ArrestResult, error)；Bounty(playerID string) int64；Query(playerID string) (PlayerWanted, error)；CrossJurisdiction(playerID, from, to string, at int64) (WantedState, error)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：

1. 档位上限、步长、强度单位、目击加成、衰减量、最低停留、证据与辖区上限必须为正；非法配置返回 ErrInvalidConfig。
2. 玩家与目击者标识不得空白，目击者视距必须为正；重复注册分别返回 ErrDuplicatePlayer 与 ErrDuplicateWitness，空白标识返回 ErrEmptyID。
3. 报案必须指向已注册且存活的玩家、已注册的目击者与已知辖区；非法严重度、空白罪行号或种类返回 ErrInvalidCrime。
4. 目击者必须属于报案辖区，距离不得超过视距，被遮蔽的目击者不得作证；分别返回 ErrWitnessOutOfJurisdiction、ErrWitnessTooFar、ErrWitnessBlocked。
5. 同一罪行号的多名目击者合并为一条证据，罪行强度按严重度与配置的强度单位折算，第二名及以后的不同目击者只按目击加成提高该证据强度；同一目击者重复报案不重复计数，合并两条证据时强度相加、目击者去重合并。
6. 同一罪行的第二名目击者只增加证据强度，不重复累加通缉档位。
7. 通缉值按步长折算档位，未达一步为 suspected，达到一步及以上为 wanted；玩家跨辖区时旧辖区证据按衰减后的比例折算，不能原样搬运。
8. 通缉值先经过最低停留时间，之后按时间差衰减；衰减后档位与状态必须重算，衰减到零回到 clean。
9. 逮捕或投降清空当前辖区证据与通缉值，赏金按每起罪行的严重度与每级悬赏额累计，只发给实际贡献的目击者，旁观者与重复报案者不得分。
10. 已死亡目标、未知玩家、已清洁辖区分别返回 ErrTargetDead、ErrUnknownPlayer、ErrAlreadyClean；被拒绝的请求不得改动记录。
11. 每名玩家的证据条数、辖区数与赏金都有硬顶，超出按对应错误拒绝，不能靠合并或转移绕过；自合并返回 ErrInvalidMerge，缺失证据返回 ErrIncidentNotFound。
12. 并发报案、衰减与逮捕必须串行化到同一玩家记录；快照覆盖目击者、玩家存活状态、证据、辖区、赏金与衰减时刻，恢复失败返回 ErrBadSnapshot 且当前记录不变。

硬约束：同一玩家的报案、合并、衰减与逮捕必须在同一临界区完成，任何查询都不能看到证据已加、通缉值未算的半条记录；快照必须原子读取，恢复要么全成要么全不成，重启后证据、辖区、赏金与衰减时刻不得丢失；同一罪行重复上报按目击者去重，逮捕与投降重复调用要返回稳定错误；证据条数、辖区数、档位与赏金都是硬上限，不能靠无限新增绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发报案与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
