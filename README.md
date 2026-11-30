# batch53-go-safety-sys2-01 / microcode_update_guard

模块路径：`gsb/batch53-go-safety-sys2-01`
包名：`task`
实现文件：`microcode_update_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-sys2-01` 导入实现）

## 题面

上个月两次微码下发之后，值班组接连收到三类告警：同一批机器里有的核报旧修订号，有的核报新修订号，重启后又有一部分核回到旧值；一台双路机器因为同一封装里混着两个步进，整批制品只装上去了半边；还有一台机器做完回退演练后，部分核上留着无法再次装载的镜像，只能整机下电。复盘发现，微码制品的代际管理、逐核装载和回读核验各写各的，装载计划没有按封装与步进分开，失败的核也没有留下可继续处理的记录。问题集中在模块 gsb/batch53-go-safety-sys2-01 的 microcode_update_guard.go，包名 task，类型 MicrocodeUpdateGuard，测试经 gsb/batch53-go-safety-sys2-01 导入。

关键方法签名保持如下：

NewMicrocodeUpdateGuard(cfg GuardConfig) *MicrocodeUpdateGuard
RegisterCore(core CoreRef, stepping int) error
RegisterArtifact(a Artifact) (Artifact, error)
PlanForPackage(pkg int, artifactID string) (LoadPlan, error)
ApplyCore(core CoreRef, artifactID string) error
VerifyCore(core CoreRef) (CoreRecord, error)
SetReadback(core CoreRef, revision uint32) error
CoresReport(pkg int) ([]CoreRecord, error)
PendingCores(pkg int) ([]CoreRef, error)
RollbackPackage(pkg int) error
CurrentGeneration(pkg int) (int, error)
OnboardCore(core CoreRef, stepping int) error
Snapshot() ([]byte, error) / Restore(data []byte) error

需要修好的行为：

1. 未受信来源的制品一律拒绝登记，不占代际号，也不进入暂存清单。
2. 制品标识为空、修订号为零或封装不存在时返回对应错误，已登记的核与代际不受影响；计划引用不存在的制品同样报未找到。
3. 同一封装同一步进下，新修订号必须严格大于当前最新修订；相等或更旧一律拒绝，旧代际不得覆盖新代际。
4. 登记成功按封装递增代际号，制品清单按代际升序返回；同一制品重复登记按幂等返回原代际，不新增代际。
5. 装载计划只纳入目标封装内与该制品步进一致的核，其余核进入跳过列表；计划要写清代际、修订号与目标核集合，目标核与跳过核都按核编号升序排列。
6. 单核装载记录预期修订号并置为已装载；目标代际低于该核当前代际时拒绝，核上的修订号保持不变。
7. 回读值与预期修订号一致才算核验通过；不一致时该核置为失败并返回错误，同时进入未完成清单。
8. 未完成清单只列未通过核验的核；失败核修正回读后可以再次核验，通过后从清单移除。
9. 回退把封装内所有核退到上一代际的修订号，代际号随之下调，核置为已回退；只有一代制品时回退失败且不改动核；装载失败的核必须保留上一代可用修订以便回退。
10. 同一封装的并发装载按核粒度结算，任意核的最终修订号与代际都要与顺序执行一致。
11. 快照要保留制品代际、逐核修订号、核验状态与未完成清单；恢复后继续装载、核验与回退的结果与中断前一致。
12. 恢复载荷损坏时报错并完整保留当前账本；热插拔上线的新核登记后要补到当前代际并进入未完成清单等待核验。

硬性约束：代际号单调递增，任何路径都不得让旧代际覆盖已核验的新代际；同一封装的并发装载、核验与回退必须在同一临界区结算，逐核结果不得互相覆盖；按封装保留的制品代际数与待核验核数都是硬上限，超限时先清理已核验的旧代际，仍然不足就拒绝登记并保留当前代。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发装载与重启恢复自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
