# batch53-go-safety-sys-01

## 题面

某批容器节点在挂载维护窗口后出现目录看得见却打不开，同一挂载点在并发访问时被重复挂载，空闲的嵌套挂载整棵留在表里，节点重启后挂载树与映射表也对不上。请在模块 gsb/batch53-go-safety-sys-01 的 automount_expiry_warden.go 里修好 AutomountExpiryWarden，补齐自动挂载的触发、占用保护与过期回收。

需要保持的公开入口：NewAutomountExpiryWarden(WardenConfig) *AutomountExpiryWarden；RegisterMap(MapEntry) error；RemoveMap(string) error；RegisterMountPoint(path, parent, key string) error；TriggerMount(path string) (TriggerResult, error)；SetBusy(path string, busy bool) error；Acquire(string) error；Release(string) error；MountTree() []MountNode；SweepExpired() ExpireReport；ForceUnmount(path string) (ExpireReport, error)；Snapshot() ([]byte, error)；Restore([]byte) error。WardenConfig 里的挂载点上限、嵌套深度、单次过期批次、空闲秒数和快照字节上限都要生效。

需要修好的行为：
1. 登记映射时键与来源都不能为空，同键再次登记返回 ErrMapKeyExists 并保留最早一条，不能被后一次登记覆盖。
2. 挂载点路径必须是绝对的规范路径，父节点必须已登记，重复登记含等价路径返回 ErrMountPointExists，父节点缺失返回 ErrParentMissing。
3. 挂载点总数达到配置上限返回 ErrMountLimitReached，子节点深度由父节点推出，超过配置深度返回 ErrMountDepthExceeded。
4. 触发嵌套路径时按自上而下补齐尚未挂载的祖先，结果按实际挂载顺序列出 MountedPaths，Depth 为被触发节点在树中的深度；对已挂载路径再次触发只返回 AlreadyMounted，不重复挂载也不改变编号；查询挂载树按父节点先于子节点、同层按路径升序返回。
5. 同一挂载点的并发触发只能有一次真正挂载，其余看到已挂载；触发失败时整条祖先链保持未挂载，不能留下半挂载。
6. 触发时使用的映射在挂载那一刻固定，节点保留来源、类型和选项；此后映射表增删改都不回溯改写已挂载实例，直到该实例被卸载。
7. 只有已挂载节点可以标记忙闲或增减引用，未挂载返回 ErrMountPointNotMounted，引用数减到零以下返回 ErrReferenceUnderflow。
8. 过期扫描只处理已挂载、非忙、引用为零且空闲达到配置秒数的叶子，单次最多回收配置批次，回收顺序自底向上且同层按路径升序；有已挂载子节点的父节点本轮不卸载，剩余仍处于过期条件且尚未卸载的节点数在报告中给出。
9. 扫描开始后才被访问的挂载点，本轮扫描必须跳过，不能被这次扫描卸载。
10. 强制卸载按子树自底向上、同层按路径升序执行，忙标记不阻止强制卸载，但任一节点仍有引用时整次拒绝并返回 ErrMountReferenced。
11. 快照包含映射表、挂载树和编号进度，恢复后挂载状态、深度和后续编号继续可用；坏数据返回 ErrBadSnapshot，超过字节上限返回 ErrSnapshotTooLarge。

硬性约束：触发、标记忙闲、引用增减、过期扫描与强制卸载会被多路并发调用，任一挂载点只能处于完整挂载或完全未挂载两种可见状态；进程重启后必须能从快照恢复挂载树并继续按原编号触发，不允许把已挂载实例重新挂一遍。验收以 go test ./... 的十五条用例全部通过为准，不得改动用例、不得跳过、不得按固定输入写死返回值；并发触发、扫描与访问竞争、重启恢复要自行构造场景验证；只做本地实现，交付源码、跑测记录和简短说明。

## 运行方式

在任务包根目录执行：

    go test ./...

模块路径：gsb/batch53-go-safety-sys-01
根包名：task
测试包：task（tests 目录，导入路径 gsb/batch53-go-safety-sys-01）
实现文件：automount_expiry_warden.go
