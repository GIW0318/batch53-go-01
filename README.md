# batch53-go-sys-virt-01 / memory_hotplug_arbiter

模块路径：`gsb/batch53-go-sys-virt-01`
包名：`task`
实现文件：`memory_hotplug_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt-01` 导入实现）

## 题面

周三凌晨，一台承载计费服务的虚拟机扩容后出现一串对不上的账：运维在控制台加了一块内存，界面立刻把可用内存调高，业务方却在来宾里看不到这块内存；撤掉一块内存时，宿主侧先把块从布局里删掉，来宾还在使用，随后不断报页面错误；一次被来宾拒绝的扩容之后，旁边几块早就确认上线的内存反而显示成待确认，值班同学只好整机重启。复盘发现，内存块的进出都没有和来宾确认对齐，槽位、NUMA 归属与待确认操作也没有记在同一本账上。问题落在模块 gsb/batch53-go-sys-virt-01 的 memory_hotplug_arbiter.go，包名为 task，类型 MemoryHotplugArbiter，测试经 gsb/batch53-go-sys-virt-01 导入。

关键方法签名保持如下：

NewMemoryHotplugArbiter(cfg LayoutConfig) (*MemoryHotplugArbiter, error)
InitLayout(blocks []BlockSpec) error
RequestAddBlock(id string, slot, numa int) (HotplugOp, error)
RequestRemoveBlock(id string) (HotplugOp, error)
ConfirmGuest(opID string, accepted bool) (MemoryBlock, error)
Block(id string) (MemoryBlock, bool)
SetNUMANode(id string, numa int) error
CancelOperation(opID string) error
RollbackPending(id string) (MemoryBlock, error)
PendingOperations() []HotplugOp
Stats() LayoutStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 初始化布局时，每块内存的大小必须等于布局固定块大小，块标识非空且不可重复，槽位必须在范围内且不能冲突；任一条件不满足则整次初始化被拒绝，不能留下半套布局。
2. 添加请求只能落在空闲且在范围内的槽位；块标识一旦用过就不能复用，目标槽位被占用时拒绝，不得静默换成别的槽位。
3. 同一块内存同一时间只允许一个未完成操作，重复的添加或移除请求返回正在进行的那笔操作并报进行中，不得再生成第二笔。
4. 添加块在来宾确认前保持待确认，宿主侧不得把它当作已上线，也不计入可用内存；确认接受后才进入在线，确认拒绝后进入失败并释放槽位。
5. 移除块在来宾确认释放前仍留在布局里并继续计入可用内存，确认释放后才从布局删除；确认拒绝则回到在线。
6. 来宾确认、取消与回滚都只能作用于尚未完成的操作，对已结束或不存在的操作返回未找到；重复确认不得再次改变块状态。
7. 取消一笔未完成的添加会让该块进入失败并释放槽位，取消一笔未完成的移除会让该块回到在线；取消不得影响其它块。
8. 回滚只撤销本次尚未确认的变更，已经在线或已经确认的块不得被回滚改动。
9. NUMA 归属只能在块处于在线时调整，目标节点必须存在；节点容量不足时整单拒绝，不得把块落到别的节点。
10. 槽位数、单机内存块数、待确认操作数都是硬上限，达到上限时新的添加请求被拒绝并保留现有块，不能靠淘汰在线块腾位。
11. 快照要包含块、槽位、NUMA 归属和确认状态，恢复要么全成要么全不成；恢复时未完成的添加转为失败、未完成的移除退回在线，已在线块保持在线。
12. 添加、确认、取消与回滚必须在同一临界区完成，并发请求只能有一笔成功；重启恢复后不得出现同一槽位两块内存或同一块两笔待确认操作。

硬性约束：槽位、单机块数与 NUMA 节点容量都是硬上限，任何入口不得越过；同一块的添加确认与取消必须原子完成，并发申请不得写出两笔待确认操作；快照必须一次性读取完整布局，恢复失败不得破坏当前布局。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发申请与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
