# batch53-go-safety-sys-03

## 题面

一次镜像构建把镜像内文件的属主全部显示成 nobody，另有挂载在传播后进入了不该看到映射的命名空间，用户命名空间销毁后挂载记录仍留在表里。请在模块 gsb/batch53-go-safety-sys-03 的 idmap_mount_warden.go 里修好 IdmapMountWarden，管理映射区间校验、属主换算与挂载生命周期。

需要保持的公开入口：NewIdmapMountWarden(IdmapConfig) *IdmapMountWarden；RegisterNamespace(namespace, parent string, ranges []IDRange) error；CreateMapMount(mountID, namespace, mountPath string, readOnly bool) (MapMount, error)；MountView(mountID string) (MapMount, error)；TranslateOwner(mountID string, hostID uint32) (OwnerView, error)；SetReadOnly(mountID string, readOnly bool) (MapMount, error)；AuthorizeNamespace(mountID, namespace string) error；Propagate(mountID, targetNamespace string) (int, error)；Unbind(mountID string) error；DestroyNamespace(namespace string) error；NarrowMapping(namespace string, ranges []IDRange) error；Snapshot() ([]byte, error)；Restore([]byte) error。IdmapConfig 的挂载数、区间数、传播深度和快照字节上限都要生效。

需要修好的行为：
1. 命名空间名不能为空且不可重复，非空父命名空间必须已登记；区间列表不能为空，单条区间长度为正，起始加长度不得越过三十二位无符号范围。
2. 同一命名空间内任意两条区间在容器侧或宿主侧都不得重叠，重叠返回 ErrRangeOverlap；区间条数超过配置上限返回 ErrTooManyRanges。
3. 建挂载要求挂载标识非空、路径绝对且规范、命名空间已存在，重复标识返回 ErrMountExists，挂载总数达到上限返回 ErrMountLimitReached。
4. 挂载在创建时按登记顺序固定命名空间的区间副本，查询返回防御性拷贝，调用方修改返回的区间不会改到内部记录。
5. 属主换算把宿主标识映射到容器侧；落在任何区间之外时显示溢出值 65534 并标记溢出，绝不能把原值透出。
6. 只读只能单向升级，已只读的挂载再次要求可写必须拒绝并保留只读，不能悄悄改回可写。
7. 传播目标必须是当前挂载所在命名空间的严格后代，兄弟或无关命名空间返回 ErrNamespaceNotAuthorized。
8. 传播只接受已授权目标，目标区间必须是挂载区间的子集，跨度超过配置深度返回 ErrPropagationDepth；重复传播同一目标幂等，不重复计数。
9. 解绑后查询与换算都返回 ErrMountNotFound；销毁命名空间前必须先解绑其全部挂载，存在子命名空间时同样按占用拒绝，返回 ErrNamespaceBusy。
10. 缩减映射时新区间必须是当前映射的子集，缩减后已有挂载拒绝新的换算并返回 ErrMappingNarrowed，但查询仍能读到挂载时冻结的旧区间视图。
11. 并发创建与解绑要有确定终态；快照保留命名空间、冻结区间、传播列表和编号进度，恢复后换算与传播继续可用，坏数据返回 ErrBadSnapshot，超限返回 ErrSnapshotTooLarge。

硬性约束：挂载创建、解绑、缩减与换算并发时，换算要么使用完整旧区间，要么返回缩减错误，不能读到一半新一半旧；重启恢复后已冻结的区间不得被当前映射覆盖。验收以 go test ./... 的十五条用例全部通过为准，不得改动用例、不得跳过、不得按固定输入写死返回值；并发创建解绑与重启恢复要自行构造场景验证；只做本地实现，交付源码、跑测记录和简短说明。

## 运行方式

在任务包根目录执行：

    go test ./...

模块路径：gsb/batch53-go-safety-sys-03
根包名：task
测试包：task（tests 目录，导入路径 gsb/batch53-go-safety-sys-03）
实现文件：idmap_mount_warden.go
