# batch53-go-game-other2-04 / launcher_update_handoff

模块路径：`gsb/batch53-go-game-other2-04`
包名：`task`
实现文件：`launcher_update_handoff.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-other2-04` 导入实现）

## 题面

更新后客服收到三类反馈：一名玩家下载到一半断网，重连后进度从零开始，流量多花几个吉字节；另一名玩家在联机对局时被更新流程结束进程，掉线扣了排位分；还有一名玩家更新后客户端起不来，想退回旧版本却发现已被清理。运维还发现，同一版本被两个入口同时点更新，切换执行两次，第二次把新版本目录覆盖成半份。落点在模块 gsb/batch53-go-game-other2-04 的 launcher_update_handoff.go，包名 task，类型 LauncherUpdateHandoff，测试经 gsb/batch53-go-game-other2-04 导入，负责版本登记、检查、分片下载、校验、暂存、切换、回滚与待重启交接。

关键方法签名保持如下：NewLauncherUpdateHandoff(config HandoffConfig) *LauncherUpdateHandoff；SetNow(now time.Time)；Publish(release Release) error；ComputeSignature(version string, chunks []ChunkSpec) string；Check(current string) (Plan, error)；Download(planID string) error；Verify(planID string) (bool, error)；Stage(planID string) error；Commit(planID string) error；Rollback(planID string) error；SetClientRunning(running bool) error；Booted(version string) error；State() (LauncherState, error)；Chunks(planID string) ([]ChunkProgress, error)；Versions() []string；Snapshot() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 版本登记先去掉标识首尾空白，空标识、重复版本、空分片表都拒绝；分片序号必须从零连续不重复，大小为正，哈希不得为空白。
2. 版本数与单版本分片数按配置上限硬顶；超限登记整笔拒绝，不写一部分。
3. 检查要求当前版本非空白且已登记；已是最新时返回标记为最新的计划；否则返回以当前版本为起点到最新版本为目标的计划，标识稳定，含分片数与字节数。
4. 计划数按配置上限硬顶，超限检查拒绝；同一对起止版本反复检查返回同一计划。
5. 下载只接受存在且未结束的计划，按分片序号推进，每个分片只记一次完成；下完进入已下载状态。
6. 校验在下载完成后才可执行，按版本与全部分片重算签名并比对登记值；一致返回真并进入已校验，不一致返回假且停在已下载，暂存与切换都拒绝。
7. 暂存要求计划已校验，未校验拒绝，重复暂存幂等成功且不改变当前版本。
8. 切换要求计划已暂存；客户端未运行时把当前版本换成新版本，旧版本留在保留清单，直到新版本首次启动成功才释放；完成后进入已切换。
9. 客户端运行中不得结束进程：切换只把计划标记为待重启并记下目标版本，当前版本不变；客户端退出时完成交接，换成新版本并清空标记。
10. 同一版本并发切换只能成功一次，后到者报错；已切换、已回滚的计划再次切换拒绝。
11. 回滚只针对已切换的计划，把当前版本恢复成原版本并标记已回滚；未切换、已回滚的回滚拒绝。
12. 状态给出当前版本、是否待重启、待切换版本、保留清单、计划总数与各计划状态；分片查询按序号返回大小、是否已下载与取用次数；快照保存版本、计划、分片进度、当前版本、保留清单与待重启状态，恢复后未完成下载可继续、已切换计划不能重开；坏载荷拒绝且不覆盖状态。

硬性约束：登记、检查、下载、校验、暂存、切换、回滚与客户端状态变更在同一临界区内完成，同一计划同时只能有一个切换成功者；待重启交接只在客户端退出时发生，任何路径都不得结束运行中的客户端；快照原子读取，恢复要么全成要么全不成，重启后进度、当前版本与保留清单不得丢失；版本数、分片数、计划数与保留版本数都是硬上限。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发切换与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
