# batch53-go-app-server2-04 / soft_delete_restorer

模块路径：`gsb/batch53-go-app-server2-04`
包名：`task`
实现文件：`soft_delete_restorer.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server2-04` 导入实现）

## 题面

多租户文档服务上线软删除后，客服连续收到几类工单：管理员删掉一个目录再恢复，期间同名目录被新建过，恢复直接报冲突；有的租户在保留期内点恢复，等待审批期间资源却被后台清理任务永久清掉；还有子目录的父目录被彻底清除后，子目录仍显示可恢复，点下去却永远失败。问题落在模块 gsb/batch53-go-app-server2-04 的 soft_delete_restorer.go，包名为 task，需要把 SoftDeleteRestorer 修好，让墓碑、级联与保留期形成可解释的状态机。

对外接口保持：
NewSoftDeleteRestorer(cfg RestorerConfig) *SoftDeleteRestorer
Create(tenant string, spec ResourceSpec) (Resource, error)
Delete(tenant, id string, at int64) (DeleteResult, error)
Cascade(tenant, id string, at int64) (DeleteResult, error)
Restore(tenant, id string, at int64) error
Purge(tenant string, at int64) (int, error)
ListDeleted(tenant string) []Tombstone
Status(tenant, id string) (ResourceStatus, error)
MarkPendingRestore(tenant, id string, pending bool) error
Snapshot() ([]byte, error)
RestoreState(data []byte) error

需要守住的行为与边界：
1. 租户、资源编号与名称去空白后不能为空；同租户重复编号返回 ErrDuplicateResource，活动资源重名返回 ErrNameConflict，不同租户之间互不影响。
2. 父资源必须存在且处于活动态，否则返回 ErrParentInactive；资源创建后登记到父资源的从属列表。
3. Delete 只墓碑化单个资源，存在活动从属时返回 ErrHasChildren，父资源保持原状。
4. Cascade 先写根墓碑再逐层写下属墓碑，返回根编号、级联到的编号序列与墓碑数，顺序为根在前、同级按编号升序。
5. 单次级联数量与租户墓碑总数都是硬上限，超限整次拒绝并返回 ErrCascadeLimit 或 ErrTombstoneLimit，不留下半棵树。
6. 墓碑记录删除时刻与保留截止时间，并保留原名称；重复删除同一资源返回 ErrAlreadyDeleted，未知资源返回 ErrResourceNotFound。
7. 恢复要求资源处于删除态，未删除返回 ErrNotDeleted；所有祖先必须处于活动态，否则返回 ErrAncestorInactive。
8. 恢复时同租户已有同名的活动资源则拒绝，返回 ErrNameConflict，既不覆盖也不合并。
9. 保留期到期且没有待恢复标记的墓碑才可被清理，清理返回条数；保留期未到时一条都不动。
10. 待恢复标记只作用于删除态资源，未知资源返回 ErrResourceNotFound；标记期间该墓碑不得被清理。
11. 父资源被永久清除后，其下属墓碑只能保留为只读，不允许再恢复。
12. 快照保存资源、墓碑、从属关系与待恢复标记；恢复后状态、保留截止时间与清理判定保持一致；载荷损坏返回 ErrBadSnapshot 且旧状态可用。

硬约束：删除、级联、恢复与清理共用同一临界区，并发下以墓碑状态为准，不能出现墓碑已删而资源仍活动的中间态；进程重启后从快照恢复，墓碑、保留期与待恢复标记不得丢失；单次级联数量、墓碑总数与保留期都是硬边界，超限拒绝而不是部分执行。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发删除与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./...
```
