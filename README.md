# batch53-go-safety-auth-05 / scim_bulk_coordinator

模块路径：`gsb/batch53-go-safety-auth-05`
包名：`task`
实现文件：`scim_bulk_coordinator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth-05` 导入实现）

## 题面

人事系统做批量入离职同步时，一次提交里后半段的操作引用了前面失败操作生成的用户，却仍然继续执行，目录里留下了指向不存在对象的引用；另一个批次里同一个 bulkId 出现了两次，后写覆盖先写，审计只能看到最后一次；还有失败阈值早已用完，剩余操作仍在逐条重试，批次结果既不是成功也不是失败。复盘发现批次只是把操作串行跑一遍，没有依赖检查、唯一性校验，也没有明确的失败阈值与未执行语义。逻辑落在模块 gsb/batch53-go-safety-auth-05 的 scim_bulk_coordinator.go，包名 task，类型 ScimBulkCoordinator，测试经 gsb/batch53-go-safety-auth-05 导入。

关键方法签名保持如下：

NewScimBulkCoordinator(cfg BulkConfig) *ScimBulkCoordinator
Config() BulkConfig
SetNow(now time.Time)
SetFailureThreshold(threshold int) error
Submit(batch BulkRequest) (BulkResult, error)
Result(batchID string) (BulkResult, bool)
Operation(batchID string, index int) (OperationResult, error)
Resolve(batchID, bulkID string) (ResolvedRef, error)
Rollback(batchID string) (int, error)
Batches() []BatchInfo
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 提交批次校验批次标识、操作列表与失败阈值；空批次、空标识、非正数或超过上限的阈值都要拒绝。
2. 方法只允许增删改补四类，路径非空；创建类操作必须带 bulkId，更新类可省略。
3. 批次操作数、单批 bulkId 数与单批依赖深度有硬上限，超限整批拒绝。
4. bulkId 在批次内唯一，只能引用本批次内更早操作；引用未知标识拒绝，引用后定义的标识按前向引用拒绝；依赖深度从无依赖操作起算为一。
5. 同一 bulkId 在批次内出现两次时整批拒绝，不能后写覆盖先写。
6. 执行严格按声明顺序，依赖操作成功后才允许后续执行；被引用操作失败时，依赖它的操作标记为未执行而不是跳过继续。
7. 失败阈值按失败次数累计，达到阈值后剩余操作统一标记未执行，不得继续调用目录，也不得把未执行算作失败。
8. 同一批次标识重复提交且内容一致时幂等，返回原结果且不重复写目录；内容不同时拒绝。
9. 单操作结果、按 bulkId 解析创建对象、批次列表与汇总计数都要可查；未成功操作的引用不得解析出对象。
10. 回滚只针对部分完成的批次，把成功操作标记为已回滚并返回条数；全部完成的批次没有可回滚内容，已回滚批次再次回滚拒绝。
11. 批次快照保留请求、逐操作结论与批量结果，恢复后解析与计数一致；批次数量与快照大小有硬上限，载荷损坏或超限不得破坏现有状态。

硬性约束：并发与原子性方面，批次校验、执行、结果写入、回滚与快照必须在同一临界区完成，并发提交的不同批次不能互相看到半批次结果，同一批次标识的并发提交只能真正执行一次。快照与重启方面，导出不得看到半更新的批次表，恢复要么全成要么全不成，重启后逐操作状态、bulkId 解析关系与失败计数不得失真。资源上限方面，操作数、bulkId 数、依赖深度、批次数与快照大小都是硬上限，不能靠拆批重提或无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发提交、依赖失败与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
