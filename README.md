# batch53-go-game-av-01 / frame_interp_planner

模块路径：`gsb/batch53-go-game-av-01`
包名：`task`
实现文件：`frame_interp_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av-01` 导入实现）

## 题面

赛事直播的回放片段上线后，观众反馈慢动作区间一卡一卡：同一段射门在六十帧的电视上有明显重影，换到三十帧的机器又变得一顿一顿；把源素材换成可变帧率之后，越到片尾，插进去的画面和原片的动作错得越多，最后一分钟甚至出现时间戳往回跳。定位到模块 gsb/batch53-go-game-av-01 的 frame_interp_planner.go，类型 FrameInterpPlanner，包名 task，请把这条插帧链路修好。

公开签名保持如下：

NewFrameInterpPlanner(cfg InterpConfig) *FrameInterpPlanner
SetTargetRate(segment string, targetFPS int) error
SubmitFrame(segment string, f SourceFrame) error
MotionField(segment string, outPTS int64) (MotionField, error)
OcclusionMask(segment string, outPTS int64) (OcclusionMask, error)
Synthesize(segment string) (SynthFrame, error)
Fallback(segment string, outPTS int64) (SynthFrame, error)
SegmentState(segment string) (SegmentState, error)
Budget(segment string) (InterpBudget, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 目标帧率只接受一至二百四十之间的整数，零、负数或超上限返回 ErrInvalidRate，设置目标帧率可以先于提交首帧，先建出空片段；空片段名返回 ErrInvalidSegment，未建立的片段调用查询、合成或回退返回 ErrUnknownSegment。
2. 源帧按显示时间提交，时间戳为负、显示时长不为正、或时间戳不大于上一帧时返回 ErrInvalidFrame；同一时间戳重复提交返回 ErrDuplicateFrame，已有帧表和相位都不改动。
3. 相邻源帧的显示间隔超过上限时，后一帧提交返回 ErrSourceGap，已缓存的帧保持不变。
4. 没有源帧时合成返回 ErrNoSourceFrames；第一个输出必须直接采用第一帧源帧，类型为 source，时间戳与源帧相同。
5. 输出时间戳严格递增，任何一次合成或回退都不得产生与上一次相同或更小的时间戳。
6. 两个源帧之间的插值输出按目标帧率在显示时间轴上取点，落在两帧之间时返回 blend 类型，并给出前后参考帧时间戳与介于零到一之间的混合比例；运动矢量长度超过上限的区间不得混合。
7. 相邻两帧中任意一帧置信度低于阈值，或该区间命中场景切换时，整段只做复制帧，类型为 repeat，并写出被复制的源帧时间戳，不得用前一镜头的运动矢量生成中间帧。
8. 遮挡区回退到最近源帧，不得把两侧像素做平均，避免出现半透明鬼影。
9. 同一对源帧之间生成的中间帧数量超过上限时，本次合成返回 ErrBudgetExceeded，之前已经输出的帧保持有效。
10. 片段缓存帧数达到上限后继续提交返回 ErrFrameCacheFull，缓存内容与相位都不改变；回退输出占已输出帧的比例超过上限后，继续合成返回 ErrFallbackRatio。
11. 不同片段各自维护目标帧率、源帧窗口与累计相位，同名片段互不影响；运动场与遮挡掩码按输出时间给出两侧合并结果，查询与预算返回该片段自己的计数。
12. 快照要保留各片段的源帧窗口、目标帧率、累计相位与输出计数，恢复后继续合成得到的下一帧与不中断时一致；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。变帧率片段按显示时间累计相位，长时间运行不得因为按帧计数而漂移。

硬性约束：提交、合成、回退与快照会被多个协程并发调用，同一片段内的相位推进必须串行，任意时刻只能有一个调用拿到某个输出时间点，重复调用不得输出同一时间戳；快照必须原子读取，恢复要么全成要么全不成。每帧合成次数、矢量搜索范围、回退比例与片段缓存帧数都是硬上限，不能靠追加状态绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发合成与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
