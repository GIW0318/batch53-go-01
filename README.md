# batch53-go-infra-cloud-04 / field_ownership_merger

模块路径：`gsb/batch53-go-infra-cloud-04`
包名：`task`
实现文件：`field_ownership_merger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud-04` 导入实现）

## 题面

配置中心改成多团队共管之后，镜像团队每次发布都会把网络团队刚写进去的副本数字段覆盖回旧值；有一次运维为了救火强制接管了副本数字段，第二天原团队照常提交，居然又被判成冲突，双方在群里对了一上午；更常见的是两个团队基于同一份旧版本各改一半，最后对象里同时出现半新半旧的字段，回滚都找不到基线。问题落在模块 gsb/batch53-go-infra-cloud-04 的 field_ownership_merger.go，包名为 task，类型 FieldOwnershipMerger，测试经 gsb/batch53-go-infra-cloud-04 导入。

关键方法签名保持如下：

NewFieldOwnershipMerger(cfg MergerConfig) *FieldOwnershipMerger
Merge(req MergeRequest) (MergeResult, error)
FieldOwner(object, path, key string) (string, bool)
Value(object, path, key string) (string, bool)
Transfer(object, from, to string, field FieldRef) error
ForceTakeover(object, manager string, field FieldRef) error
RemoveManager(object, manager string) ([]FieldRef, error)
Compare(object string, desired DesiredState) ([]FieldDiff, error)
Conflicts(object string) ([]Conflict, error)
Version(object string) (int64, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 管理方或对象名为空白时整次提交被拒绝，分别返回 ErrInvalidManager 与 ErrInvalidObject；三个字段集合全空时返回 ErrEmptyMerge，被拒绝的提交不创建对象也不占所有权；不存在的对象返回 ErrObjectNotFound。
2. 新对象的首个提交基线版本为 0，成功后对象版本从 1 开始；每次实际改写字段内容的成功提交只把版本加一。
3. 一个标量字段同一时间只有一个所有者，列表字段按元素键归属，映射字段按具体键归属；不同键互不冲突。
4. 提交方改写他人拥有的字段且未声明强制接管时，整次提交进入冲突：所有字段都不落盘，对象版本不变，Conflicts 记录字段、原所有者与提交方，自身无冲突的字段也一样不应用。
5. 强制接管必须在提交中显式声明并记录原所有者；接管后所有权转移给新管理方，原所有者再提交同一字段仍判冲突，不会悄悄拿回所有权。
6. 基线版本必须等于对象当前版本；基于旧版本的提交返回 ErrVersionConflict，不产生任何部分字段合并，也不推进版本。
7. 同一管理方重复提交相同内容按幂等处理：返回已应用、Changed 为假、版本不加一；内容确实变化才增加版本。
8. 所有权转移只能由当前所有者发起，转移后只有新所有者可以继续写该字段；强制接管针对单个字段生效并留下原所有者记录。
9. 移除管理方只释放其独占的字段，不删除已写入的值；共享列表或映射中仍由其他管理方拥有的元素键保持原归属。
10. Compare 按字段路径与键升序比较对象内容与期望内容，只输出有差异的字段，并区分只在对象中、只在期望中与值不同三种情况。
11. 单对象管理方数、单管理方字段数与冲突记录数都是硬上限，管理方或字段超限时拒绝并保留现有所有权，冲突记录满时淘汰最旧记录；被拒绝的提交不改变对象与版本。
12. 快照包含对象内容、字段所有权、版本与最近冲突；载荷损坏返回 ErrBadSnapshot 且不破坏当前表，恢复后所有权不得指向不存在的管理方。

硬性约束：同一对象的提交必须按版本串行判定，并发提交只能有一个基于当前版本的提交生效，其余按版本冲突返回，不能出现半新半旧的字段；快照必须原子读取，恢复要么全成要么全不成，重启后所有权与版本不得丢失；单对象管理方数与单管理方字段数是硬上限，超限时拒绝新管理方或新字段；冲突记录满时淘汰最旧记录。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交、强制接管与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch53-go-infra-cloud-04
go test ./...
```
