# batch53-go-safety-other-01

## 题面

某医疗数据平台按分类给影像、账单和审计日志设置保留期，上季度合规抽查连出三起事故：一份仍在诉讼冻结期内的账单在夜间到期扫描后被直接清理，法务只能从离线备份里找回；一批已经解除冻结的影像没有按原到期日判定，系统把它们从头重新计时，本该到期的数据又多留了一年；还有一次对象存储超时，处置任务把失败记成了成功，台账里对象消失而存储上仍在，账实从此对不上。请补齐模块 gsb/batch53-go-safety-other-01 的 retention_hold_controller.go，类型为 RetentionHoldController，把分类保留、法律冻结和到期处置做成一条可核对的链路。

需要落地的公开能力：NewRetentionHoldController(RetentionConfig) *RetentionHoldController；RegisterPlan(RetentionPlan) error；ExtendRetention(class string, extra time.Duration) error；ClassifyObject(dataset, objectID, class string, storedAt time.Time) error；Reclassify(objectID, class string, effectiveAt time.Time) error；DueDate(objectID string) (time.Time, bool, error)；PlaceHold(LegalHold) error；ReleaseHold(holdID string, at time.Time) error；ScanDue(now time.Time) ([]Disposition, error)；RecordDisposition(Disposition) error；Snapshot() ([]byte, error)；Restore([]byte) error。

边界与故障口径如下：

1. 保留计划以分类为键：分类去空白后非空、保留时长为正才可登记；同一分类重复登记返回 ErrPlanExists，计划数超过 MaxPlans 返回 ErrPlanLimit，各项上限配置为 0 表示不启用该上限。
2. 对象入库登记 dataset、对象号和分类：dataset 与对象号去空白后非空、入库时点非零，否则返回 ErrInvalidObject；分类必须已登记，否则返回 ErrUnknownClass；对象号重复返回 ErrObjectExists；新登记对象状态为 active；单分类对象数超过 MaxObjectsPerClass 返回 ErrObjectLimit。
3. 到期日由入库时点与所属分类的保留时长共同确定；保留只允许向后延长，传入零或负的延长时间返回 ErrRetentionShrink，已生效的到期日不得提前。
4. 法律冻结按冻结号、对象号、依据和非空理由登记；冻结号重复返回 ErrHoldExists，冻结总数超过 MaxHolds 返回 ErrHoldLimit，解除不存在的冻结返回 ErrHoldNotFound。
5. 冻结优先于到期：已冻结对象在扫描结果里只以 blocked_hold 出现，不得被记为已处置；处置落库时对象仍处于冻结的，返回 ErrObjectHeld 并保持原状。
6. 冻结解除后按原到期日重新判定，不重新计时；到期日不因冻结或解冻发生改变。
7. 扫描只列出已到期且未处置的对象，未到期对象不出现在结果里；同一对象处置成功后不再出现在后续扫描中，重复处置返回 ErrAlreadyDisposed。
8. 处置失败必须保留对象并留下原因：失败记录的原因非空，对象状态为 failed，下一次扫描还能再次列到它；未知结果码、失败无原因、或对未到期对象记已处置，一律返回 ErrInvalidDisposition。
9. 改分类必须给出生效时点，生效时点晚于入库时点；生效前旧计划继续约束该对象，生效后新计划接管，且新到期日不得早于原到期日。
10. 扫描开始后到达的冻结同样要生效，本次扫描不得处置该对象；并发冻结与处置的最终状态必须唯一且可解释。
11. 快照导出计划、对象、冻结和处置状态，恢复后到期日、冻结关系与失败原因一致；快照超过 MaxSnapshotBytes 返回 ErrSnapshotTooLarge，损坏载荷返回 ErrBadSnapshot。

硬约束：冻结与处置可能并发到达，同一对象同一时刻只能留下一个最终状态；进程重启后凭快照恢复，恢复前后的到期日、冻结关系和失败原因必须逐项一致；计划数、单分类对象数、冻结数和快照大小都是硬上限，超限一律报错，不得静默淘汰已有记录。

验收口径：go test ./... 的 15 条用例必须全部通过，测试文件不得改动、不得跳过、不得按固定输入写死返回值；并发冻结与处置、重启后恢复要自行构造场景验证；只做本地实现。

## 模块信息

- 模块路径：`gsb/batch53-go-safety-other-01`
- 包名：`task`
- 源文件：`retention_hold_controller.go`
- 测试文件：`tests/test_retention_hold_controller_test.go`

## 运行方式

在模块根目录执行：

```bash
go test ./...
```
