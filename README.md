# batch53-go-game-render-05 / caustic_projection_planner

模块路径：`gsb/batch53-go-game-render-05`
包名：`task`
实现文件：`caustic_projection_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render-05` 导入实现）

## 题面

泳池关卡换水后，池底焦散图案整片重烘，帧时间从十六毫秒涨到两百毫秒；把泳池换成浅水后旧光斑还在，深度已经改变；拆掉一侧池壁后那块接收面依然有光斑。问题集中在模块 gsb/batch53-go-game-render-05 的 caustic_projection_planner.go，类型 CausticProjectionPlanner，包名 task，测试经 gsb/batch53-go-game-render-05 导入。

现有接口保持如下：NewCausticProjectionPlanner(cfg PlannerLimits) *CausticProjectionPlanner；Limits() PlannerLimits；SetMedium(mediumID string, m Medium) error；MediumFor(mediumID string) (Medium, bool)；RegisterProjector(spec ProjectorSpec) error；RegisterReceiver(spec ReceiverSpec) error；BindReceiver(projectorID, receiverID string) error；Bindings(projectorID string) ([]string, error)；UnbindReceiver(receiverID string) error；BuildCaustic(projectorID string) (AtlasPage, error)；AtlasPage(projectorID string) (AtlasPage, bool)；SetIntensity(projectorID string, intensity float64) error；Animate(projectorID string, phase float64) error；Sample(projectorID string, point Vec3) (Caustic, error)；BeginFrame()；Budget() BudgetReport；Query(projectorID string) (Projector, bool)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为与边界：

1. 投影源标识为空、光照方向为零向量、强度越界或水面相位越界时登记失败，返回 ErrInvalidProjector，被拒源不占名额。
2. 重复投影源返回 ErrDuplicateProjector，投影源总数超上限返回 ErrProjectorCap。
3. 介质标识为空、厚度为负、折射率低于一或吸收为负返回 ErrInvalidMedium；厚度为零是合法介质。
4. 接收面标识为空或法线为零向量返回 ErrInvalidReceiver，重复标识返回 ErrDuplicateReceiver。
5. 绑定未知投影源返回 ErrUnknownProjector，未知接收面返回 ErrUnknownReceiver，单投影源绑定数超上限返回 ErrReceiverCap；同一投影源内重复绑定同一接收面只保留一条。
6. 生成要求介质已配置，否则返回 ErrMissingMedium；投影源没有绑定接收面返回 ErrNoReceiver，且不得占用图集页。
7. 图集按最小空闲页分配，页分辨率等于配置值，首次生成代际为一；页数耗尽返回 ErrAtlasFull，已有页不受影响，两个投影源不得共用同一页。
8. 每帧生成次数是硬预算，超出返回 ErrGenerationBudget，BeginFrame 后重新计数；重复生成同一源按新代际覆盖原页，重新生成前旧内容仍可读。
9. 强度只接受零到四，越界或非数值返回 ErrInvalidIntensity，强度为零表示关闭光斑但保留页；水面相位只接受零到一，越界或非数值返回 ErrInvalidPhase。
10. 水面相位变化只重生成受影响页，不整图集重烘。
11. 接收面被移出场景后立即解绑，图集页保留到本轮结束再回收；焦散强度按介质厚度衰减，厚度为零时归零而不是取最大，厚度为正且强度为正时采样强度为正。
12. 采样要求页已生成、介质存在且点位有限，否则返回稳定错误；快照保留投影源、图集页、接收面绑定与相位，载荷损坏返回 ErrBadSnapshot 且不破坏旧图集，恢复后采样结果与恢复前一致；限额零值取对应默认，预算分别统计投影源、占用页、绑定接收面与本帧生成次数。

硬性约束：并发生成与绑定必须看到同一版图集，不得一边解绑一边把光斑写进已移除的接收面；投影源数、页数、每页分辨率、绑定接收面数与每帧生成次数是硬上限，不能靠重复生成绕过；快照必须原子读取，恢复要么全成要么全不成，恢复后不得继续使用已移除的接收面。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发生成与解绑请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
