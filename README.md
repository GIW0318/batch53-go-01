# batch53-go-infra-sre-05 / restore_drill_verifier

模块路径：`gsb/batch53-go-infra-sre-05`
包名：`task`
实现文件：`restore_drill_verifier.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre-05` 导入实现）

## 题面

季度恢复演练结束，审计退回三份报告：一份写着通过，可逐项记录里必检的索引校验是红的；一份演练中途失败，临时恢复空间却一直挂在宿主机上，下一批演练排不进去；还有一份已归档的旧演练被重新打开补测，结论栏从失败改成通过。复盘还发现，有人恢复还没结束就点了校验，报告缺一半校验项也算通过；同一备份集同一周期出了两条通过记录；快照重启后，恢复中的演练被直接当成通过继续往下走。问题落在模块 gsb/batch53-go-infra-sre-05 的 restore_drill_verifier.go，包名为 task，类型 RestoreDrillVerifier，测试经 gsb/batch53-go-infra-sre-05 导入。

关键方法签名保持如下：

NewRestoreDrillVerifier(cfg DrillConfig) *RestoreDrillVerifier
RegisterBackupSet(id string, spec BackupSetSpec) error
PlanDrill(backupSetID, cycleID, pointID string) (Drill, error)
StartDrill(drillID string) (Drill, error)
ReportRestore(drillID string, succeeded bool) error
Verify(drillID, check string, passed bool) (Drill, error)
AppendNote(drillID, note string) error
Archive(drillID string) (Drill, error)
DrillState(drillID string) (Drill, bool)
History(backupSetID string) []Drill
Evidence(drillID string) []Evidence
TempUsage() TempUsage
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 登记备份集要校验标识、恢复点、必检项与空间：标识空白、恢复点为空或标识重复、必检项为空或重名、必检目标为空、临时空间非正都返回 ErrInvalidBackupSet；重复标识返回 ErrBackupSetExists；单备份集必检项超过上限返回 ErrCheckLimit。
2. 计划演练要校验备份集、周期与恢复点：未知备份集返回 ErrBackupSetNotFound，空白周期返回 ErrInvalidCycle，未知恢复点返回 ErrRecoveryPointNotFound；恢复点必须覆盖全部必检目标，缺一返回 ErrTargetMissing；同一备份集已有进行中演练时再计划返回 ErrDrillInProgress。
3. 同一备份集同一周期最多一条通过记录：该周期已经通过时再计划返回 ErrCycleAlreadyPassed；失败记录允许在同一周期重新发起。
4. 启动演练只能从已计划进入恢复中，并按声明申请隔离临时空间；未知演练返回 ErrDrillNotFound，空间容量不足返回 ErrTempSpaceExhausted，进行中演练数达到上限返回 ErrActiveDrillLimit；重复启动返回同一演练，不重复占用空间。
5. 上报恢复结果只能在恢复中进行，否则返回 ErrInvalidState：成功进入校验中；失败判为失败并释放隔离空间，不得留下挂载。
6. 逐项校验只能在校验中进行，否则返回 ErrInvalidState；校验项必须已声明，未知项返回 ErrUnknownCheck，同一项只能记录一次，重复返回 ErrCheckRecorded；全部必检项都记录且都通过才判通过。
7. 任一必检项失败即判失败，已完成的其他校验记录原样保留为证据，不得整份丢弃。
8. 校验证据不可改写，只能追加说明，空说明返回 ErrNoteRequired；已归档演练不得重新打开，补录只能追加说明，不能改动结论。
9. 归档只接受通过或失败的演练，其他状态返回 ErrInvalidState；归档后释放隔离空间；重复归档或对进行中的演练归档一律拒绝。
10. 临时空间按演练独立记账，归还幂等；未结束演练占用的空间不能被新演练挤占。
11. 进行中演练数、单备份集校验项数、证据记录数、临时空间容量都是硬上限；证据写满后新的记录返回 ErrEvidenceLimit，其余上限达到时拒绝新动作并保留已有记录。
12. 快照要包含演练状态、校验项与证据索引；恢复后已归档保持归档，恢复中的演练转为失败而不是继续，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一备份集同一时间不得并行恢复，同一周期最多留下一条通过记录；隔离空间的申请与释放必须成对且幂等，失败路径也不例外；证据只追加、不覆盖，归档后不得重开；快照必须原子读取，恢复要么全成要么全不成；四项上限硬顶，不能靠追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；失败释放与归档重开请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
