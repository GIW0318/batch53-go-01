# batch53-go-data-crawl-03 / render_readiness_gate

模块路径：`gsb/batch53-go-data-crawl-03`
包名：`task`
实现文件：`render_readiness_gate.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl-03` 导入实现）

## 题面

采集集群把页面渲染从固定等待改成就绪判定后，抽取成功率反而下降：单页应用的路由已经切好，正文区域还在水合，抽取器却已经把加载占位当成内容存了下来；另一个站点每五秒发一次心跳，网络永远不算静默，任务只能等到整轮超时；还有几个门户的广告位每两秒轮播一次，DOM 变更计数一直上涨，正常的正文早已稳定，页面却被判成不稳定。问题落在模块 gsb/batch53-go-data-crawl-03 的 render_readiness_gate.go，包名 task，类型 RenderReadinessGate：页面从加载开始，依次观察网络静默、DOM 稳定与水合完成，全部达成才算就绪，超时只能降级，不能冒充就绪。

关键方法签名保持如下：

NewRenderReadinessGate(cfg GateConfig) *RenderReadinessGate
SetNow(now time.Time)
Begin(pageID string, cfg PageConfig) error
ObserveNetwork(pageID, kind string, at time.Time) error
ObserveMutation(pageID string, delta int, at time.Time) error
MarkHydrated(pageID string, at time.Time) error
Wait(pageID string) (ReadinessResult, error)
State(pageID string) (PageState, error)
Timeout(pageID, reason string) (ReadinessResult, error)
Query() []PageState
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 页面标识为空白返回 ErrInvalidPageID；同一页面重复开始跟踪返回 ErrDuplicatePage；同时跟踪的页面数达到上限返回 ErrPageLimit。
2. 静默窗口为负或超过该页最大等待时长返回 ErrInvalidQuietWindow；变更上限不为正时按配置默认值处理。
3. 对未跟踪页面的网络观察、DOM 观察、水合标记、等待与超时都返回 ErrUnknownPage；观察时间早于页面开始或早于同一路观察的最近时间返回 ErrTimeRegression。
4. 首次文档请求计入网络静默，长轮询与心跳请求不计入静默但仍记录忽略次数；忽略模式条数有上限。
5. 网络静默要求连续一个完整静默窗口没有有效请求；窗口未满不得进入网络静默阶段。
6. DOM 稳定要求连续一个完整稳定窗口没有有效节点增删或可见文本变化；广告轮播与计数器抖动不重置窗口。
7. 单次 DOM 变更数为零或负数返回 ErrInvalidDelta；累计变更数超过上限返回 ErrChangeLimit，且不把超额部分计入。
8. 水合完成标记记录首次完成时刻，重复标记不改变该时刻；水合完成只说明前端框架初始化结束，不能单独把页面判成就绪。
9. 阶段按加载、网络静默、DOM 稳定、水合完成推进；只有三项条件同时满足才返回就绪，等待结果要列出已经达成的阶段。
10. 超过最大等待时长仍未达成全部条件时，只能降级并把已达成阶段与未达成原因保留下来，不得返回就绪。
11. 显式超时必须带原因，空白原因返回 ErrReasonRequired；已经就绪的页面不能再被降级，返回 ErrPageTerminal；就绪或降级后页面进入终态，后续观察返回 ErrPageTerminal。
12. 快照保留阶段、计时起点、最近网络与变更时间、变更计数、水合标记与忽略规则；载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态；恢复后已就绪页面不得退回加载态。

硬性约束：开始跟踪、网络观察、DOM 观察、水合标记与等待判定必须原子，并发观察不得让同一页面的阶段倒退或让变更计数越过上限；快照必须原子读取，恢复要么全成要么全不成，重启后阶段、计时起点与变更计数不得丢失；跟踪页面数、静默窗口、稳定窗口、变更计数与忽略模式都是硬限制。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发观察与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
