# batch53-go-game-render-02 / area_light_ltc_planner

模块路径：`gsb/batch53-go-game-render-02`
包名：`task`
实现文件：`area_light_ltc_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render-02` 导入实现）

## 题面

上周四夜城关卡上线后，美术发现广场地砖上有一圈硬边光斑，退回编辑器重摆光源也不消失；同一场景切成轻薄外观后又出现整块过曝，帧率从六十掉到二十。排查发现面光源的形状与缩放每次改完都还在用旧的光照表，物体上的光源清单也从不重排。问题落在模块 gsb/batch53-go-game-render-02 的 area_light_ltc_planner.go，类型 AreaLightLtcPlanner，包名 task，测试经 gsb/batch53-go-game-render-02 导入。

现有接口保持如下：NewAreaLightLtcPlanner(cfg PlannerLimits) *AreaLightLtcPlanner；Limits() PlannerLimits；RegisterLight(spec LightSpec) (int, error)；SetShape(id string, spec LightSpec) error；BakeLtc(shape LightShape, bucket int) (LtcTable, error)；TableFor(shape LightShape, bucket int) (LtcTable, bool)；AssignToObject(objectID, lightID string) error；LightsFor(objectID string) ([]string, error)；EvaluateDiffuse(objectID string, point, normal Vec3) (Shade, error)；EvaluateSpecular(objectID string, point, normal, view Vec3, roughness float64) (Shade, error)；BucketFor(roughness float64) (int, error)；Invalidate(lightID string) error；BeginFrame()；Budget() BudgetReport；Query(lightID string) (LightSpec, bool)；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为与边界：

1. 光源标识为空、形状未知或能量不为正时登记失败，返回 ErrInvalidLight，被拒光源不占名额。
2. 缩放三个分量都必须为正的有限值，否则返回 ErrInvalidScale；非均匀缩放的面光源按支持范围最大的轴降级为等效圆盘，不得沿用旧形状的表。
3. 重复标识返回 ErrDuplicateLight，光源总数超过上限返回 ErrLightCap，已有光源不得被覆盖。
4. 粗糙度只接受零到一，返回四档档位，零落最低档、一落最高档，越界返回 ErrInvalidRoughness。
5. 表按形状与档位两个维度生成，档位越界返回 ErrInvalidRoughness，形状未知返回 ErrInvalidLight；同一键重复烘焙返回同一代表且状态为可用，表尺寸不超过配置上限。
6. 形状或缩放一旦变化，该形状下所有档位的表整体换代并立即不可用，采样先返回 ErrMissingTable，重新烘焙后按新代际可用。
7. 物体清单：物体标识为空返回 ErrInvalidObject，光源未知返回 ErrUnknownLight，单物体光源数超上限返回 ErrObjectCap；同一光源重复登记到同一清单只保留一次贡献，不重复累加能量。
8. 清单排序先按支持范围与能量从大到小，两者都相同按标识升序，查询结果每次一致。
9. 没有清单的物体求漫反射返回 ErrNoLights，范围内光源的漫反射值为正的有限数。
10. 镜面求值样本数落在配置上限内，低粗糙度按有限样本加能量补偿，补偿后镜面值为正；观察者位于背面时只取漫反射项，镜面项按零处理而不是取绝对值。
11. 每帧求值次数是硬预算，超出返回 ErrEvaluationBudget，BeginFrame 后重新计数。
12. 快照保留光源、表代际、物体清单与预算计数，恢复后可继续求值；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态；限额零值取对应默认，预算分别统计光源数、可用表数、本帧求值次数与镜面样本数。

硬性约束：形状变更、表换代与求值必须在同一临界区完成，同一次求值只能看到同一代表，不得一半旧代一半新代；单物体光源数、表尺寸、每帧求值次数与镜面样本数是硬上限，不能靠重复登记绕过；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发登记与失效请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
