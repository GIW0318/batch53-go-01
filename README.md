# batch53-go-game-other2-01 / xr_anchor_fusion

模块路径：`gsb/batch53-go-game-other2-01`
包名：`task`
实现文件：`xr_anchor_fusion.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-other2-01` 导入实现）

## 题面

周五下午，展厅里的三副头显接入同一张空间地图，观众看到同一张桌子上叠出两个位置不同的标记；运维把其中一副摘下来重新定位，回来后标记整体偏了半米，重启服务后已绑定的标记又要重新校准。问题集中在模块 gsb/batch53-go-game-other2-01 的 xr_anchor_fusion.go，包名 task，类型 XrAnchorFusion，测试经 gsb/batch53-go-game-other2-01 导入。请把这套多设备空间锚点融合修到可用。

关键方法签名保持如下：NewXrAnchorFusion(config FusionConfig) *XrAnchorFusion；RegisterDevice(deviceID string, mapID string) error；ReportAnchor(deviceID string, anchor AnchorPose) (Anchor, error)；Fuse(mapID string) ([]Anchor, error)；Relocalize(deviceID string, pose Pose) (Binding, error)；Bind(deviceID, anchorID string) error；Unbind(deviceID, anchorID string) error；Anchor(anchorID string) (Anchor, bool)；Devices(mapID string) []string；State(mapID string) (MapState, error)；Snapshot() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 设备注册先去掉标识首尾空白，设备或地图标识为空都拒绝；同一设备重复注册同一地图幂等成功，改注册到别的地图报错且保留原绑定；设备数与地图数按配置上限硬顶，未配置的用默认值。
2. 上报前必须确认设备已注册；锚点标识为空、置信度不在大于零且不超过一的范围、位姿含非有限数、上报时刻为零值，一律拒绝，失败不留观测。
3. 同一设备对同一锚点的重复上报按上报时刻覆盖；时刻不新于已有观测的按旧观测拒绝，且不得把已经融合出的位姿回退。
4. 同一地图内锚点标识相同、与簇当前融合位姿的距离不超过合并阈值的观测并入同一共享锚点；超过阈值的另立一个共享锚点，一个观测只能属于一个簇。
5. 共享锚点的位姿与置信度按参与观测的置信度加权平均，权重取置信度本身；成员键由设备与本地锚点标识拼成，融合结果给出参融成员与观测条数。
6. 不同地图的观测与共享锚点互不混合，Fuse 只返回指定地图的结果并按共享锚点的标识升序排列；地图不存在报错，地图存在但没有锚点时返回空列表。
7. 时间窗口只让最新上报时刻往前一个窗口内的观测参与融合，更早的观测保留用于追溯，但不影响本轮位姿与置信度。
8. 重定位按新的设备位姿重算该设备对每个已绑定锚点的相对偏移，返回的绑定带设备标识、新位姿与偏移表；没有绑定返回空偏移表且不报错，设备未知或位姿非法报错。
9. 绑定要求设备与锚点同图，锚点必须已融合存在；重复绑定同一锚点幂等成功，解绑不存在的绑定报错，单设备绑定数受上限。
10. 单图锚点数、单锚点观测数、单设备绑定数都是硬上限，超限在上报与绑定入口整笔拒绝，不能先写入再裁剪。
11. State 要给出该图的设备数、锚点数、绑定数、保留观测总数与每个共享锚点的参融成员数；未注册的地图返回错误。
12. 快照要保存地图、设备、观测、共享锚点、绑定与重定位结果，恢复后继续融合且标识与绑定一致；损坏载荷拒绝且不破坏当前状态。

硬性约束：注册、上报、融合、绑定与解绑在同一临界区内完成，同一设备同一锚点的并发上报只能留下一条观测；Fuse 与 State 读取时不得看到半完成的簇；快照必须原子读取，恢复要么全成要么全不成，重启后已融合标识、成员与绑定不得丢失；地图数、设备数、锚点数、观测数与绑定数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发上报与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
