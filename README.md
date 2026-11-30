# batch53-go-game-other2-05 / player_survey_ledger

模块路径：`gsb/batch53-go-game-other2-05`
包名：`task`
实现文件：`player_survey_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-other2-05` 导入实现）

## 题面

版本更新后的玩家问卷刚投放半小时，运营就发现同一名玩家用两个入口各交了一份，配额却只扣了一次；另一名玩家在第一题选了“没参加过”，第二题本该隐藏，接口仍然收下了答案；匿名问卷导出时，报表里居然带着玩家标识，隐私评审直接打回。更麻烦的是服务重启后，已经提交的玩家又能重新开一份，配额统计也从零开始。问题集中在模块 gsb/batch53-go-game-other2-05 的 player_survey_ledger.go，包名 task，类型 PlayerSurveyLedger，测试经 gsb/batch53-go-game-other2-05 导入。请把这套投放、分支与配额台账修到可用。

关键方法签名保持如下：NewPlayerSurveyLedger() *PlayerSurveyLedger；Define(survey SurveySpec) error；Eligible(playerID string) (bool, error)；Start(playerID, surveyID string) (Session, error)；Answer(sessionID, questionID string, answer Answer) error；Submit(sessionID string) (Receipt, error)；Quota(surveyID string) (QuotaState, error)；Questions(surveyID string) ([]Question, error)；Status(sessionID string) (string, error)；Answers(sessionID string) ([]AnswerRecord, error)；Snapshot() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 问卷定义要校验标识非空白且不重复，题目数、选项数与配额组数受上限约束；题目标识唯一、每题至少一个非空选项，分支只能引用前面的题目及其真实选项。
2. 配额组标识唯一、上限为正；没有合法配额组的问卷不得登记，失败的定义不得占用问卷标识。
3. 资格查询对空白玩家返回明确错误；有剩余配额且尚未提交过该问卷的玩家视为有资格，配额已满或已提交过的玩家不得再进入。
4. 开始答卷要校验玩家与问卷存在，同一玩家同一问卷只能提交一次；已提交、已有进行中的会话或配额组全部满员时都要拒绝，配额名额在开始答卷时即预留，不能等到提交才扣。
5. 配额组按定义顺序选择第一个有余额的组，各组独立计数不得超卖；配额查询按同序返回每组已用与剩余，总量为各组上限之和。
6. 答题只接受进行中的会话，题目必须属于该问卷、选项必须属于该题，同一题不得重复作答；分支题目只有在它的前序题目答案命中条件时才可作答，被跳过的题目不能提交答案。
7. 提交封存会话并返回回执，回执要带会话、问卷、配额组、匿名标记与去重令牌；同一会话重复提交返回明确错误，提交后不得再改答案。
8. 提交不重复扣减配额，配额已在开始答卷时计入；提交失败不得把会话置为已提交，也不得消耗新的名额。
9. 匿名问卷只保留去重令牌，不保存玩家标识，但同一玩家仍不得重复提交；非匿名问卷的回执按普通口径返回。
10. 快照要保存问卷定义、会话、答案、各组配额与去重令牌；恢复后已提交的会话不能再次提交，答案与配额计数必须与快照一致，坏载荷拒绝且不覆盖当前台账。
11. 定义问卷、开始答卷、答题、提交与配额查询在同一台账内串行；题目数、选项数、配额组数、单问卷会话数与玩家在途会话都设上限，不能无限追加。

硬性约束：同一玩家同一问卷的并发开始只能成功一次，同一会话的并发提交只能封存一次；配额预留在并发下不得超卖，提交与配额计数必须在同一临界区内完成；快照必须原子读取，恢复要么全成要么全不成，重启后去重令牌、已提交状态与配额用量不得丢失；题目、选项、配额组与会话数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发重复提交与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
