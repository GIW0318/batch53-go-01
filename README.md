# batch53-go-game-av-03 / equirect_projection_planner

模块路径：`gsb/batch53-go-game-av-03`
包名：`task`
实现文件：`equirect_projection_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av-03` 导入实现）

## 题面

全景演唱会切到立方体输出后，头显里出现两类怪画面：天顶方向一圈像素被抹成同一条颜色，抬头时像顶着一块平盖；六个面的接缝处偶尔闪出一条彩色细线，快速转头时还会凭空缺一个面，要等一两秒才补上。运维把面尺寸和扩边参数调大后，问题更明显，值班同学判断是布局表和接缝数据没有对上。落点在模块 gsb/batch53-go-game-av-03 的 equirect_projection_planner.go，类型 EquirectProjectionPlanner，包名 task，请把这条投影链路修好。

公开签名保持如下：

NewEquirectProjectionPlanner(cfg ProjectionConfig) *EquirectProjectionPlanner
SetLayout(l ProjectionLayout) error
ProjectFace(id FaceID) (FaceInfo, error)
SeamPadding() ([]SeamEdge, error)
PoleFilter(rows int) (PolePlan, error)
LodForViewport(vp Viewport) (int, error)
FaceMap() (map[FaceID]FaceInfo, error)
Validate() error
Query(id FaceID) (FaceInfo, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 布局的面尺寸、扩边像素与视口级别数各有上下限，越界返回 ErrInvalidLayout；未设置布局就投影、扩边或取视口级别返回 ErrNoLayout。
2. 只接受六个固定朝向的面标识，其它标识返回 ErrUnknownFace；同一面重复投影返回 ErrDuplicateFace，已有面的尺寸、版本与采样数都不改动。
3. 单面采样数是面尺寸的平方，超过每面重采样预算返回 ErrBudgetExceeded，不得截断后照常登记。
4. 每次成功投影把面版本加一，查询返回该面最新的尺寸、扩边与采样数；面表读取返回副本，调用方改动副本不影响规划器。
5. 校验要求六个面全部就位，缺面返回 ErrMissingFace；布局未设置时校验返回 ErrNoLayout。
6. 扩边计划覆盖六个面的四条边，共二十四条，每条宽度等于布局里的扩边像素；扩边只复制相邻面的真实采样，边界外坐标不得回绕到对侧边缘。
7. 极点滤波只接受一至上限之间的行数，零、负数或超限返回 ErrInvalidPoleRows；极点行按面积权重归一，不能把顶部一行直接复制到整个极冠。
8. 视口按朝向与视场角选择面分辨率级别，视场角越小级别越高，级别落在零到层数减一之间；偏航、俯仰或视场角越界返回 ErrInvalidViewport。
9. 级别切换保留已经生成的相邻面，切换瞬间不得出现空白面。
10. 快照保留布局、面表、面版本与级别表，恢复后继续投影得到的面版本接着递增；载荷损坏返回 ErrBadSnapshot 且不破坏当前布局与面表。
11. 非法布局、重复面与缺面都不得改变已有面表，任何一次失败调用之后，已生成面的版本与采样数保持原值。

硬性约束：面尺寸、每面重采样预算、扩边像素与视口级别数都是硬上限，不能靠追加表项绕过；并发生成不同面时必须看到同一版布局，版本号唯一且连续；快照必须原子读取，恢复要么全成要么全不成，不得混用两版接缝。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发生成与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
