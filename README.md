# batch53-go-data-crawl-04 / consent_banner_handler

模块路径：`gsb/batch53-go-data-crawl-04`
包名：`task`
实现文件：`consent_banner_handler.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl-04` 导入实现）

## 题面

合规采集上线后，值班同学发现三件事：欧洲站点的同意弹窗把整页遮住，抽取器把弹窗文案当成正文；另一个站点选了仅必要，弹窗确实消失了，但页面脚本仍在加载统计类资源，复核时才发现偏好根本没有写入；还有几个站点的按钮藏在 Shadow DOM 里，选择器命中了不可见的副本，点击一直落空，重试次数很快用完。问题落在模块 gsb/batch53-go-data-crawl-04 的 consent_banner_handler.go，包名 task，类型 ConsentBannerHandler：按站点与辖区维护同意策略，检测普通 DOM、Shadow DOM 与同源 iframe 中的弹窗，选择后复核偏好是否真正生效，并把成功的策略按站点记忆下来。

关键方法签名保持如下：

NewConsentBannerHandler(cfg HandlerConfig) *ConsentBannerHandler
SetNow(now time.Time)
SetPolicy(p ConsentPolicy) error
Detect(site string, probe BannerProbe) (DetectedBanner, error)
Choose(site, mode string, categories []string) (ConsentChoice, error)
Verify(site string, verified bool, reason string) error
Remember(site string) (SiteMemory, error)
Reopen(site string) error
Query(site string) (SiteState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 站点为空白返回 ErrInvalidSite；辖区不在白名单返回 ErrUnknownJurisdiction；选择模式不是接受全部、仅必要或拒绝之一返回 ErrInvalidMode；站点数达到上限返回 ErrSiteLimit。
2. 未配置策略就检测返回 ErrPolicyNotFound；弹窗层级为负或超过最大层级返回 ErrInvalidLayer；探针中没有可见且可点击的候选按钮返回 ErrBannerNotDetected。
3. 检测覆盖普通 DOM、Shadow DOM 与同源 iframe；Shadow DOM 内的按钮只在宿主可见且可点击时才算命中，不可见副本不参与选择。
4. 检测结果要给出弹窗层级、可点击按钮数与去重后的分类列表，分类按名称升序；全部按钮不可点击时不得进入可操作状态。
5. 未检测到弹窗就选择返回 ErrBannerNotDetected；弹窗复核关闭后再选择返回 ErrAlreadyClosed；尝试次数达到上限返回 ErrAttemptsExhausted。
6. 选择模式为空时使用策略模式；显式模式与策略不一致返回 ErrModeNotAllowed；模式值非法返回 ErrInvalidMode。
7. 分类只对仅必要模式生效，未在策略分类内的值返回 ErrInvalidCategory，超出分类上限返回 ErrCategoryLimit；接受全部与拒绝路径忽略分类列表。
8. 复核必须存在待复核的选择，否则返回 ErrNoPendingChoice；复核失败要记录原因并保留可再次选择的状态。
9. 拒绝路径必须复核偏好已经生效；弹窗只是隐藏、偏好没有写入时按失败处理，不能记成成功。
10. 复核成功后写入站点记忆并关闭弹窗，记忆包含模式、分类与验证时刻；同一页面重复出现弹窗时按站点记忆直接复用上次选择，不重复消耗尝试次数。
11. 重新打开在没有站点记忆时返回 ErrNoMemory；有记忆时用上次选择重新打开弹窗，已关闭状态被解除；读取记忆在没有记忆时返回 ErrNoMemory，查询未跟踪站点返回 ErrSiteNotFound。
12. 快照保留策略、站点记忆、尝试计数与最近结果；载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态；恢复后不得对同一弹窗重复点击，也不得把拒绝误记成接受。

硬性约束：检测、选择、复核与记忆写入必须原子，并发检测与选择不得让同一弹窗被重复点击或让尝试次数越过上限；快照必须原子读取，恢复要么全成要么全不成，重启后策略、站点记忆与尝试计数不得丢失；每站点尝试次数、弹窗层级、分类数与记忆条数都是硬限制。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发选择与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
