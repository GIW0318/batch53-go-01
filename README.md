# batch53-go-app-server2-05 / migration_version_runner

模块路径：`gsb/batch53-go-app-server2-05`
包名：`task`
实现文件：`migration_version_runner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server2-05` 导入实现）

## 题面

一次跨机房发版后，数据库迁移出现三起事故：某个分支把编号 7 的脚本提前执行，之后的 5、6 再也跑不进去；另一位同学改了已执行脚本的校验和，工具照样重跑了一遍，把索引建重；最严重的一次是执行机失联，锁过期后新执行者直接接管，没有发现上一个执行者留下的是脏状态。问题落在模块 gsb/batch53-go-app-server2-05 的 migration_version_runner.go，包名为 task，需要把 MigrationVersionRunner 修好，让版本、校验和与执行锁形成闭环。

对外接口保持：
NewMigrationVersionRunner(cfg RunnerConfig) *MigrationVersionRunner
Plan(pending []Migration) ([]Migration, error)
Apply(owner string, batch []Migration, at int64) (ApplyResult, error)
Status() RunnerStatus
Lock(owner string, at int64) (LockInfo, error)
Unlock(owner string) error
MarkFailed(owner string, version int, reason string) error
Repair(owner string, version int, checksum string) error
Rollback(owner string, toVersion int) error
Applied() []int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要守住的行为与边界：
1. 待执行列表为空返回 ErrNoPending；版本号必须落在配置区间内，越界返回 ErrVersionRange；名称与校验和去空白后为空返回 ErrInvalidMigration。
2. 同一批出现重复版本返回 ErrDuplicateVersion；单批条数超过上限返回 ErrBatchTooLarge，整批拒绝。
3. 版本只能升序无缺口推进：首批从配置下限开始，此后每一步都必须紧接上一个已执行版本，跳号或回退返回 ErrVersionGap。
4. 已执行版本再次出现在待执行列表中返回 ErrAlreadyApplied；已执行版本的校验和不可改变，不一致时返回 ErrChecksumMismatch 并保留原记录。
5. 锁按持有者与租约生效：同一时刻只有一个持有者，他人持锁期间申请返回 ErrLockHeld；持有者本人可延长租约；空持有者返回 ErrInvalidOwner。
6. 执行必须由锁持有者发起，未持锁、持有者不符或租约已过都返回 ErrLockNotHeld，且不写入任何版本。
7. 执行按升序记录版本与校验和，返回本次真正新增的版本与最后版本；重复提交已执行前缀按幂等跳过，不重复计数。
8. 执行失败由持有者上报：只能上报下一个待执行版本，编号不符返回 ErrInvalidFailure，原因为空返回 ErrInvalidReason。
9. 进入脏状态后，规划与执行都必须先停下，只允许修复或显式回滚，不能直接重跑失败版本。
10. 修复必须针对当前脏版本并给出校验和，状态不脏或版本不符返回 ErrNotDirty；修复成功后该版本计为已执行。
11. 回滚只能回到已执行版本或零，且移除该版本之后的全部已执行记录；目标不合法返回 ErrInvalidRollback。
12. 快照保存已执行集合、校验和、脏状态与锁；恢复后版本继续推进，锁仍归原持有者；载荷损坏返回 ErrBadSnapshot 且旧状态可用。

硬约束：锁申请、执行、失败上报、修复、回滚共用同一临界区，并发执行者不能同时写入版本；进程重启后从快照恢复，已执行集合与校验和不得回退；锁租约过期后新执行者必须先确认没有脏状态才能接管；单批条数、版本区间与租约长度都是硬边界，超限拒绝而不是截断。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发执行与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./...
```
