# batch53-go-game-render2-04 / layer_blend_compositor

模块路径：`gsb/batch53-go-game-render2-04`
包名：`task`
实现文件：`layer_blend_compositor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render2-04` 导入实现）

## 题面

图层树改版后，主界面的弹窗合成开始漏效果：组内的相乘模式被套到每个子层上，整组该压暗一次却压暗了三次；裁剪遮罩把组外的主界面也切掉半块；背景被临时清空时，非正常模式的图层没有底色，直接把上一帧缓存拉进来，画面闪一帧旧内容；不透明度为零的图层仍在参与运算，组边界越算越大，缓存键也对不上。美术逐层对照，数值都对，一进游戏就整体发灰。问题落在模块 gsb/batch53-go-game-render2-04 的 layer_blend_compositor.go，包名 task，类型 BlendCompositor，测试经 gsb/batch53-go-game-render2-04 导入。

关键方法签名保持如下：

NewBlendCompositor(cfg BlendConfig) *BlendCompositor
AddMask(mask MaskSpec) (MaskID, error)
AddLayer(layer LayerSpec) (LayerID, error)
SetBlend(layer LayerID, mode BlendMode) error
SetOpacity(layer LayerID, opacity float64) error
MakeGroup(layers []LayerID, mode BlendMode) (GroupID, error)
SetClip(group GroupID, mask MaskID) error
Composite(region Rect) (Image, error)
SetBackdrop(image Image) error
SetCacheLimit(n int) error
CacheStats() CacheStats
Invalidate(layer LayerID) error
Query(layer LayerID) (LayerState, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 图层名称非空白且唯一；矩形宽高为正、坐标非负；不透明度取零到一，混合模式只取正常、相乘、滤色，颜色通道各自取零到一；任一非法整层拒绝。
2. 图层与组的总数有上限，组也占节点；遮罩名称非空白且唯一，矩形宽高为正，透明度数组长度等于宽乘高，每个值取零到一；非法遮罩拒绝且不占编号。
3. 正常模式按直通透明度覆盖：不透明度为零的图层不参与合成，也不改变组边界；图层不透明度与颜色自身透明度都要生效，组的不透明度作用于整组结果。
4. 相乘与滤色按通道计算；组内子层先各按自己的模式合成，再让整组按组模式与背景混合一次，组模式不得下沉到每个子层重复计算。
5. MakeGroup 至少一个成员，成员必须同父、互不重复，模式合法；新组占据首个成员原位，子节点顺序与传入一致，组边界取所有后代矩形并集；组深度按嵌套层数计并受上限约束。
6. 裁剪只作用于组内结果，组外图层与背景不变，只有组能挂裁剪；遮罩透明度乘到组结果的透明度上，遮罩矩形必须与组边界完全一致，尺寸不符拒绝。
7. 背景图宽高为正、像素数与通道合法，只在需要时读取；没有背景或区域在背景之外按透明处理，不得回退到上一帧缓存。
8. 合成区域宽高为正、坐标非负、像素总数不超上限；输出按行优先，背景采样使用画布绝对坐标，超出背景的部分保持透明。
9. 缓存键同时包含区域与树版本；任何图层、组、遮罩或背景变更都要让旧结果失效；上限可设为零关闭缓存，超限按最近最少使用淘汰，统计区分命中、未命中与淘汰。
10. 树的增删改、裁剪与合成必须串行；快照保存树结构、模式、不透明度、遮罩、背景、缓存上限与缓存键，恢复后同一区域的合成结果逐像素一致，载荷损坏返回 ErrBadSnapshot 且不破坏当前树。
11. 图层数、组深度、缓存条目与单次合成像素数都是硬上限；查询要给出节点类型、父节点、子节点顺序、边界与所挂遮罩，未知节点返回 ErrLayerNotFound。

硬性约束：图层树修改与合成共用同一临界区，合成期间不得读到半更新的父子关系；快照必须原子读取，恢复要么全部成功要么全部失败，重启后组模式、裁剪遮罩与背景不得丢失；缓存条目与单次合成像素数都有硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发合成与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
