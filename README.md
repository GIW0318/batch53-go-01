# batch53-go-safety-vuln-05 / storage_layout_auditor

模块路径：`gsb/batch53-go-safety-vuln-05`
包名：`task`
实现文件：`storage_layout_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln-05` 导入实现）

## 题面

一次合约升级后，老用户的质押余额全部读成零，链上监控发现实现合约把新变量插到了已有变量前面，所有后续槽位整体后移；另一条链上，审计报告把常量与不可变量也算进槽位预算，导致布局比对出现一堆假碰撞；还有一份代理合约的初始化函数可以被重复调用，报告里却没有单独提示。问题集中在模块 gsb/batch53-go-safety-vuln-05 的 storage_layout_auditor.go，包名 task，类型 StorageLayoutAuditor，测试经 gsb/batch53-go-safety-vuln-05 导入。该类型需要补齐合约登记、变量声明、继承线性化、槽位分配、两个版本的布局比对、碰撞标记与审计结论。

关键方法签名保持如下：

NewStorageLayoutAuditor(cfg LayoutConfig) *StorageLayoutAuditor
RegisterContract(id string, spec ContractSpec) error
DeclareVariable(contractID string, decl VariableDecl) error
Linearization(contractID string) ([]string, error)
AssignSlots(contractID string) ([]SlotAssignment, error)
SlotOf(contractID, variable string) (int, bool)
CompareVersions(oldID, newID string) (LayoutDiff, error)
MarkCollision(oldID, newID string) []Collision
Verdict() LayoutVerdict
ExportSnapshot() ([]byte, error)
RestoreSnapshot(data []byte) error

需要修好的行为：

1. 合约标识为空白时登记拒绝并返回 ErrInvalidContract；基类未登记返回 ErrBaseNotFound，不得隐式建出基类。
2. 继承顺序按声明顺序深度优先、基类先于派生类，同一合约只出现一次；线性化长度超过配置上限返回 ErrInheritanceDepth。
3. 同一合约内变量名重复，或派生合约重复声明基类已有变量，返回 ErrDuplicateVariable，不得静默覆盖。
4. 常量与不可变量不占槽；状态变量按线性化顺序从零开始连续分配，映射与动态数组各占一个槽位并记录元素类型。
5. 登记后追加变量走 DeclareVariable，校验与登记一致；被拒的追加不得改变已有布局。
6. 合约总数与变量总数超过配置上限分别返回 ErrContractLimit 与 ErrVariableLimit，整份登记失败。
7. 版本比对要分别给出新增、删除与变更三类结果，变更项写出新旧槽位与新旧类型。
8. 同一变量名在升级后换了槽位判 slot_moved 碰撞，换了类型判 type_changed 碰撞，两种情况都要落到碰撞列表。
9. 新增变量只能追加在末尾；追加在末尾不算碰撞，已有变量的槽位与类型必须保持不变；插入到中间即使类型兼容也要判碰撞。
10. 代理合约的初始化函数存在重复调用风险时要单独标记，不能折进槽位碰撞计数。
11. 碰撞按版本对累计到结论，重复标记同一版本对的同一变量只计一次；结论写出合约数、变量数与碰撞数，并逐条列出碰撞，Findings 与碰撞数一致。
12. 快照超过配置上限返回 ErrSnapshotTooLarge；恢复整体替换现有状态，载荷损坏返回 ErrBadSnapshot 且不动现有数据。

硬约束：合约登记、槽位分配与版本比对会被多个审计协程并发调用，同一次结论只能看到一份完整布局，导出快照时不得读到半登记的合约；追加变量只允许在末尾推进，已分配的槽位不得回退或重排；快照恢复要么全部生效要么完全不生效，进程重启后线性化顺序、槽位与碰撞记录必须原样恢复；合约数、变量数、继承深度与快照大小四项都是硬上限。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发审计与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
