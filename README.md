# batch53-go-game-av2-04 / lens_distortion_mapper

模块路径：`gsb/batch53-go-game-av2-04`
包名：`task`
实现文件：`lens_distortion_mapper.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av2-04` 导入实现）

## 题面

体育转播切到长焦端后，画面四角被拉成弧形，场边广告牌的字弯成一片；换回广角又出现一圈黑边；更怪的是变焦停在相邻两个档位之间时，同一块广告牌的位置会跳一下，回放导出时已经修好的画面又被重新处理成另一种形变。问题落在模块 gsb/batch53-go-game-av2-04 的 lens_distortion_mapper.go，类型 DistortionMapper，包名 task，测试通过 gsb/batch53-go-game-av2-04 导入。请把这条档位选择与去畸变链路修好。

公开签名保持如下：

NewDistortionMapper() *DistortionMapper
SetNow(now time.Time)
AddProfile(profile LensProfile) error
SelectProfile(lens string, zoom float64) (ProfileID, error)
ActiveProfile() (ProfileID, bool)
SetOutput(size Size) error
SetCropMode(mode CropMode) error
BuildMap(profile ProfileID) (WarpMap, error)
Apply(frame Frame) (Frame, error)
UndistortPoint(p Point) (Point, error)
ProjectPoint(p Point) (Point, error)
Invalidate(profile ProfileID) error
SetCacheLimit(n int) error
MapStats() MapStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 档位登记校验镜头标识、变焦值、焦距、主点、畸变系数、标定分辨率与过期时间，畸变系数绝对值不超过一，缺项或越界返回 ErrInvalidProfile；同镜头同变焦重复登记返回 ErrDuplicateProfile，档位总数超上限返回 ErrProfileLimit；档位标识按登记顺序从 1 递增分配。
2. 选择档位按不高于请求变焦的最高档位命中，低于最低档返回 ErrNoProfile；空镜头标识返回 ErrInvalidProfile，非正变焦返回 ErrInvalidZoom；已过期的档位返回 ErrProfileExpired，不允许退回单位映射；未登记的档位在构建映射或作废缓存时返回 ErrUnknownProfile。
3. 变焦恰好落在两档中间时选择较低档位，并在统计里记为近似。
4. 输出尺寸有上下限，越界返回 ErrInvalidSize；尺寸改变后已生成的映射全部作废，缓存条数归零。
5. 映射按输出像素逐点生成，给出源坐标与是否有效；超出源画面的像素标为无效，不允许采样到画面外；未设置输出尺寸时构建映射返回 ErrNoOutput。
6. 边缘处理支持填黑与缩放两种模式，未知模式返回 ErrInvalidCropMode；缩放模式下边缘区域按比例放大，不是镜像或复制。
7. 应用映射要求先选档位并设置输出尺寸，缺一返回 ErrNoProfileSelected 或 ErrNoOutput；输入帧分辨率与像素数据必须与该档位标定一致，否则返回 ErrFrameShape。
8. 去畸变与重投影在同一档位和容差内互为逆运算；主点偏移后重投影仍以原始主点为基准，不跟随去畸变后的中心。
9. 映射缓存以档位与输出尺寸为键，容量有上限，超出时淘汰最旧一条并计数；重复构建同一键必须命中缓存而不是重建；缓存容量参数越界返回 ErrInvalidCacheLimit；作废某个档位后该档位的映射全部失效，需要重新构建。
10. 统计返回档位数、缓存条数、构建次数、命中次数、淘汰次数与近似选择次数。
11. 快照保存档位、当前选择、输出尺寸、裁剪模式与缓存键，恢复后同一键直接命中缓存且不重新解析外部标定文件；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：档位切换、映射重建与缓存淘汰会被多个协程并发调用，同一档位的重建必须串行，任何时刻读方只能看到完整映射或缓存未命中两种状态；档位数、缓存容量与输出尺寸都是硬上限，不能靠新增档位绕过；快照必须原子读取，恢复要么整份生效要么返回错误。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定坐标写死结果；并发重建与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
