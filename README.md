# batch53-go-game-av2-02 / redaction_track_editor

模块路径：`gsb/batch53-go-game-av2-02`
包名：`task`
实现文件：`redaction_track_editor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av2-02` 导入实现）

## 题面

剪辑组在送审版本里发现两个问题：一段路人入镜的画面，打码框在人物走到画面中间后突然停住，后面几帧完全没跟住；另一段被柱子挡住的镜头，复核通过的版本导出后柱子后面又冒出一块方形模糊。更麻烦的是同一帧被两条跟踪路径同时覆盖时，模糊范围叠成一团，边缘明显比单条路径更糊。问题落在模块 gsb/batch53-go-game-av2-02 的 redaction_track_editor.go，类型 RedactionTrack，包名 task，测试通过 gsb/batch53-go-game-av2-02 导入。请把这条跟踪与渲染链路修好。

公开签名保持如下：

NewRedactionTrack() *RedactionTrack
CreateTrack(clip ClipID, region Rect, start, end time.Time) (TrackID, error)
AddKeyframe(track TrackID, at time.Time, region Rect) error
MoveKeyframe(track TrackID, index int, region Rect) error
RemoveKeyframe(track TrackID, index int) error
SetBlur(track TrackID, radius float64) error
MarkOcclusion(track TrackID, from, to time.Time) error
FrameAt(track TrackID, at time.Time) (Region, bool, error)
Render(track TrackID, frame Frame) (Frame, error)
RenderClip(clip ClipID, frame Frame) (Frame, error)
Review(track TrackID, reviewer string) error
Keyframes(track TrackID) ([]Keyframe, error)
Stats() TrackStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 创建路径校验片段标识非空、区域宽高为正、起止时间严格递增，分别返回 ErrInvalidClip、ErrInvalidRect 与 ErrInvalidWindow；路径总数、单条路径关键帧数、遮挡区间数与模糊半径都有硬上限，超限分别返回 ErrTrackLimit、ErrKeyframeLimit、ErrOcclusionLimit 与 ErrInvalidBlur；路径标识按创建顺序生成 track-1、track-2。
2. 关键帧时间必须落在路径窗口内且严格晚于前一帧，越界返回 ErrOutOfRange，顺序错误返回 ErrKeyframeOrder；关键帧序号越界返回 ErrBadIndex，删除唯一关键帧返回 ErrLastKeyframe。
3. 相邻关键帧之间按时间比例做线性插值，区域的四个分量都参与；窗口之外不生效，返回不可见。
4. 最后一个关键帧之后到路径结束保持该帧区域，不向画面外推算。
5. 遮挡区间内的帧不输出打码框，恢复快照后也不补画被遮挡期间的框；空区间或起止颠倒返回 ErrInvalidOcclusion，遮挡区间超出路径窗口返回 ErrOutOfRange。
6. 模糊半径修改只影响之后渲染的帧，已导出的片段不追溯重渲。
7. 多条路径在同一帧重叠时按外接矩形取并集，模糊半径取其中最大值而不是相加；该片段没有路径时按未命中处理，不报错。
8. 渲染帧必须属于该路径的片段，否则返回 ErrForeignClip；时间不在窗口内返回 ErrOutOfRange；命中打码时帧的模糊标记置位并写入区域，渲染结果记入计数。
9. 复核需要复核人名非空，空名返回 ErrReviewerRequired；已复核的路径再改关键帧、增删关键帧都要清除复核标记并重新进入待复核。
10. 统计返回路径数、关键帧总数、遮挡区间总数、已复核与待复核路径数和渲染次数，未知道路一律返回 ErrUnknownTrack。
11. 快照保存路径、关键帧、遮挡区间、模糊半径与复核状态，恢复后同一时刻的区域逐项一致，复核标记与统计也要还原；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。
12. 修改关键帧、复核与渲染会并发发生，同一条路径上的编辑必须串行，渲染读到的关键帧集合要么是改动前的完整集合要么是改动后的完整集合。

硬性约束：路径、关键帧与遮挡区间都是只增记录，任何上限都按条数硬顶，不能靠追加空记录绕过；渲染与编辑共享同一份路径表，读方不得看到半份改动；快照必须原子读取，恢复要么整份生效要么返回错误，不允许留下部分恢复的路径。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定关键帧写死结果；并发编辑与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
