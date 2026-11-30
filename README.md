# batch53-go-game-render-03 / motion_blur_planner

模块路径：`gsb/batch53-go-game-render-03`
包名：`task`
实现文件：`motion_blur_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render-03` 导入实现）

## 题面

竞速关卡更新相机后，玩家一过弯就看到整屏拖影，切镜那一帧尤其明显，透明挡板后面还拉出一条不该有的残影；车辆同帧被两套逻辑各提交一次速度时，拖影长度直接翻倍。问题出在模块 gsb/batch53-go-game-render-03 的 motion_blur_planner.go，类型 MotionBlurPlanner，包名 task，测试经 gsb/batch53-go-game-render-03 导入。

现有接口保持如下：NewMotionBlurPlanner(cfg PlannerLimits) *MotionBlurPlanner；Limits() PlannerLimits；SetViewport(width, height int) error；TileCount() int；SetShutter(angleDeg float64) error；ShutterAngle() float64；SetCamera(cam Camera) error；CutCamera(cameraID int) error；SubmitVelocity(v Velocity) error；TileMax(frame uint64) ([]Tile, error)；Reconstruct(frame uint64) (FrameResult, error)；Quality(radius float64) (int, error)；ExcludeLayer(layer string) error；ExcludedLayers() []string；Query(objectID string) (Velocity, bool)；FrameBudget() FrameBudgetReport；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为与边界：

1. 快门角度只接受大于零且不超过三百六十度，其余含非数值返回 ErrInvalidShutter；未设置时取默认的一百八十度。
2. 视口宽高必须为正，瓦片按瓦片尺寸向上取整铺满，瓦片总数超上限返回 ErrTileCap 且保留原视口。
3. 相机标识不得为负，否则返回 ErrInvalidCamera；对非当前相机执行切镜同样返回 ErrInvalidCamera。
4. 速度提交的对象标识为空返回 ErrInvalidObject，图层未知返回 ErrUnknownLayer，屏幕速度出现非有限值返回 ErrInvalidVelocity。
5. 排除层只接受已知图层，未知图层返回 ErrUnknownLayer；被排除层再提交速度返回 ErrLayerExcluded，查询到的排除层按名称升序，排除集合随快照保留。
6. 采样档位按半径决定：半径为零只出一份清晰样本，半径到上限时每瓦片样本数拉到配置上限，负半径或非数值返回 ErrInvalidRadius。
7. 瓦片最大半径遍历全部瓦片，半径按配置上限截断而不是丢弃整帧，每个瓦片带档位与样本数。
8. 重建只接受已经做过瓦片最大值的那一帧，帧号不符或尚未准备返回 ErrFrameIncomplete，产出的帧号必须与请求帧号一致。
9. 每帧总采样数封顶，超出按瓦片扫描顺序逐瓦片截断，单个瓦片至少一份，不得整帧丢弃。
10. 镜头切换帧只输出清晰帧并把速度历史清零，不把切镜前的速度拖到新镜头，该帧的瓦片采样按一份清晰样本计算。
11. 透明层不写入主速度缓冲，只在合成阶段按自身速度单独处理；同一对象一帧多次提交速度时取最新有效值，不累加成双倍拖影。
12. 快照保留快门、视口、切镜标记、瓦片档位与排除层，恢复后设置一致；载荷损坏返回 ErrBadSnapshot 且不破坏当前设置；限额零值取对应默认，预算报告给出本帧提交数、已准备帧、瓦片数与总采样数。

硬性约束：同一帧的并发提交与重建必须看到完整的同一份速度缓冲，不得一半新一半旧；最大半径、每帧采样预算与瓦片数是硬上限，超限只截断不换帧；快照必须原子读取，恢复要么全成要么全不成，恢复后不得把切镜前的速度带进新镜头。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与切镜请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
