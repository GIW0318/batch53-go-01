# batch53-go-safety-sys2-04 / exec_fd_manifest

模块路径：`gsb/batch53-go-safety-sys2-04`
包名：`task`
实现文件：`exec_fd_manifest.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-sys2-04` 导入实现）

## 题面

服务启动器换版之后，安全组在一次巡检里发现两个问题：同一个服务的两个实例几乎同时启动，后启动的实例继承了前一个实例留下的临时套接字，两个进程能互相读到对方的请求；另一个服务把数据库凭据管道带进了子进程，事后在子进程的环境里能直接读凭据。还有一次清单更新把监听句柄按类别放行，同一描述符又在具体列表里被禁止，两个版本的行为对不上，回滚后清单版本还退了一格。复盘发现，启动前只核对了名字，没有按清单逐句柄结算，执行后也没有复核存活句柄。问题集中在模块 gsb/batch53-go-safety-sys2-04 的 exec_fd_manifest.go，包名 task，类型 ExecFdManifest，测试经 gsb/batch53-go-safety-sys2-04 导入。

关键方法签名保持如下：

NewExecFdManifest(cfg GuardConfig) *ExecFdManifest
RegisterService(spec ServiceManifest) (int, error)
UpdateManifest(spec ServiceManifest, expectedVersion int) (int, error)
ComputeInherited(service string, handles []Handle) ([]int, error)
CheckBeforeExec(service string, handles []Handle) (ExecPlan, error)
CloseUnlisted(service string, handles []Handle) ([]int, error)
VerifyAfterExec(service, instance string, survivors []Handle) (VerifyResult, error)
BeginInstance(service, instance string) error
EndInstance(service, instance string) error
Manifest(service string) (ServiceManifest, bool)
Issues() []Issue
Snapshot() ([]byte, error) / Restore(data []byte) error

需要修好的行为：

1. 服务名为空、描述符为负数或清单条目超过上限时拒绝登记，不占服务名额。
2. 同名服务重复登记拒绝，已登记清单与版本不受影响。
3. 登记成功版本为一；更新必须携带当前版本号，不匹配整次拒绝并保留旧清单。
4. 更新成功版本加一，条目重新校验，版本号单调递增且不得回退。
5. 标准输入输出按类别永远放行，任何清单都不得把它们放进关闭集合。
6. 清单里列出的类别按类别放行，命中类别的句柄可以继承；具体句柄条目优先于类别放行：显式允许的句柄继承，显式禁止的句柄即使类别允许也不得继承。
7. 敏感句柄一律不得继承，发现即整份拦截、记录一条异常并返回错误，计划里仍要列出被拦截句柄。
8. 未列入清单的句柄进入关闭集合，关闭集合与继承集合都按描述符数值升序返回且不含重复。
9. 同一服务的两个实例并发启动时各按同一版本清单结算，不得看到对方的临时句柄；执行前检查只能看到完整旧版本或完整新版本。
10. 实例数达到上限时拒绝启动；实例结束后释放名额，可在同一服务上继续启动。
11. 执行后核验只接受清单内的存活句柄；发现未列入句柄仍存活时整份拦截并记录，不静默放过，也不允许把责任推给子进程。
12. 快照保留清单版本、条目与最近核验结果；恢复后版本与条目一致，旧版本不得重新生效。

硬性约束：清单读取与版本更新必须原子，执行前检查要么看到完整旧版本要么看到完整新版本；同一服务的实例配额与条目数都是硬上限，超限拒绝而不是覆盖旧清单；快照恢复要么全成要么全不成，损坏的载荷不得破坏现有清单。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发启动与快照恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
