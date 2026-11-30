# batch53-go-safety-sys-05

## 题面

灰度节点换成按路径授权的容器策略后，写日志目录被放行，切换子配置后回不到原配置，被删除的可执行文件反而拿到放行。请在模块 gsb/batch53-go-safety-sys-05 的 apparmor_profile_warden.go 里修好 ApparmorProfileWarden，管理配置文件加载、进程附着、执行转换、帽子与投诉模式。

需要保持的公开入口：NewApparmorProfileWarden(ProfileConfig) *ApparmorProfileWarden；LoadProfile(Profile) error；DeleteProfile(name string) error；Attach(pid int, profileName string) (Attachment, error)；Detach(pid int) error；CurrentAttachment(pid int) (Attachment, error)；ExecTransition(pid int, targetPath string) (Attachment, error)；EnterHat(pid int, hatName string) (Attachment, error)；ExitHat(pid int) (Attachment, error)；SetMode(name string, mode ProfileMode) (ProfileMode, error)；ModeOf(name string) (ProfileMode, error)；Access(pid int, targetPath, perm string, isDir bool) (AccessResult, error)；Snapshot() ([]byte, error)；Restore([]byte) error。ProfileConfig 的配置文件数、单配置规则数、帽子深度和快照字节上限都要生效。

需要修好的行为：
1. 加载要求名称非空且唯一，模式只能是强制或投诉，配置文件数达到上限返回 ErrProfileLimit，单配置规则数超限返回 ErrRuleLimit。
2. 规则路径必须绝对且规范，通配只允许末尾一段星号且前缀非空，权限只接受读写执行与内存映射四种，指定执行转换目标时必须同时具备执行权限，否则返回 ErrInvalidRule。
3. 路径匹配区分文件与目录，目录规则不能授权文件访问，文件规则也不能授权目录访问；不带通配的规则只命中完全相同的路径；通配只在声明前缀之下匹配任意层级，不能命中前缀本身，也不能跨到相邻前缀，例如 /var/log 下的通配不得命中 /var/logx。
4. 附着要求进程号为正且配置文件已加载，一个进程只保留一条配置栈；重复附着同一配置幂等，换另一配置返回 ErrAlreadyAttached，解除附着后查询返回 ErrNotAttached。
5. 访问裁决只按命中的规则授权所列权限；强制模式下未命中要拒绝并留痕，投诉模式下未命中要放行并留痕。
6. 投诉模式只记录不拒绝，且不得改变其它配置文件在强制模式下的结论。
7. 执行转换只能进入已加载且非帽子的配置；强制模式下没有匹配的执行规则返回 ErrExecDenied，规则未指定目标时继承当前配置，目标缺失返回 ErrTransitionTargetMissing。
8. 帽子只能进入已加载且标记为帽子的配置，层级达到配置深度返回 ErrHatDepth，没有帽子时退出返回 ErrNoHat；退出帽子要回到父配置，不能跳到最外层默认配置。
9. 删除配置文件时，仍被附着或仍被其它配置当作执行目标的要拒绝并返回 ErrProfileInUse。
10. 被删除的可执行文件仍按加载时的路径规则裁决，不能因为路径消失就放行。
11. 并发加载、删除与附着要有确定终态；快照保留配置文件、规则、模式与进程配置栈，恢复后访问与退出帽子继续可用，坏数据返回 ErrBadSnapshot，超限返回 ErrSnapshotTooLarge。

硬性约束：配置栈与规则表在并发加载、删除、附着和执行转换时只能呈现完整旧视图或完整新视图，不能出现规则半更新；重启恢复后进程的配置栈深度与当前配置必须与快照一致。验收以 go test ./... 的十五条用例全部通过为准，不得改动用例、不得跳过、不得按固定输入写死返回值；并发加载删除与恢复场景要自行构造验证；只做本地实现，交付源码、跑测记录和简短说明。

## 运行方式

在任务包根目录执行：

    go test ./...

模块路径：gsb/batch53-go-safety-sys-05
根包名：task
测试包：task（tests 目录，导入路径 gsb/batch53-go-safety-sys-05）
实现文件：apparmor_profile_warden.go
