# batch53-go-data-analysis-05

模块路径：`gsb/batch53-go-data-analysis-05`
包名：`task`
源文件：`materialized_view_refresher.go`

## 题面

物化视图接入依赖图后，凌晨刷新经常只刷了一半：上游视图变脏却没有传下游，查询在切换瞬间读到半新半旧的结果，某个上游刷新失败还把下游一起拖成不可用。值班同学只能整图重刷，刷新一次要占用整个分析集群，业务侧等不起也不敢停。请修复 gsb/batch53-go-data-analysis-05 的 materialized_view_refresher.go 里的 MaterializedViewRefresher，让依赖传播、刷新水位和世代发布重新一致。

接口签名保持：NewMaterializedViewRefresher(cfg RefresherConfig) *MaterializedViewRefresher；RegisterView(name string, dependencies []string) error；BaseTableVersion(table string, version int64) error；BaseWatermark(table string) (int64, bool)；DirtySet() []string；RefreshOrder() ([]string, error)；StartRefresh(view string) (RefreshJob, error)；SubmitRefresh(job RefreshJob, readWatermark int64) (RefreshResult, error)；Publish(generation int64) error；CurrentGeneration() int64；Invalidate(view string) error；State(view string) (ViewState, bool)；DeleteView(name string) error；Snapshot() ([]byte, error)；Restore([]byte) error。

边界如下。1. 视图名为空或重复时拒绝注册，重复注册返回 ErrViewExists。2. 依赖出现环时整次注册被拒绝并保持原依赖图，返回 ErrDependencyCycle；未注册为视图的依赖名按基表处理。3. 基表变更先把直接依赖该表的视图标脏，再沿依赖图向所有下游传播，直接依赖与间接依赖都要在脏集合里可见，脏集合按视图名升序返回。4. 刷新只能读取不早于触发水位的基表版本；读到更旧版本时本次刷新失败并保持脏状态，返回 ErrStaleRead。5. 同一视图同时只允许一个刷新在进行，重复启动返回 ErrRefreshInProgress；只有脏视图能启动刷新，干净视图启动返回 ErrViewNotDirty。6. 发布以世代为单位原子切换，查询方要么看到完整的旧世代，要么看到完整的新世代，不能看到半个视图；发布失败时所有已提交结果保持未发布，旧世代继续服务。7. 刷新期间基表又发生变更时，本次发布后视图要重新变脏，不能标为干净。8. 下游视图只依赖上游的已发布世代，上游刷新失败时下游保持旧世代可用。9. 删除仍有下游依赖的视图被拒绝，且不改变依赖图。10. 脏集合长度、单视图依赖数和保留世代数都有上限，达到上限时拒绝新的基表变更并保留已有脏标记，返回 ErrLimitExceeded。11. 快照要包含依赖图、基表水位和世代指针，恢复后已发布世代不得回退，依赖关系仍能继续传播脏标记。12. 刷新任务与启动时的世代绑定，同一发布周期内启动的多个刷新共用同一个待发布世代，任务过期、视图不符或世代不符时整体拒绝，返回 ErrUnknownJob。

硬约束：同一视图的刷新任务只能提交一次，已提交结果在新世代发布前不得对其他视图可见；脏标记在刷新成功并发布之前不得清除；世代指针只增不减；刷新顺序必须保证上游先于下游，下游不得越过未发布的上游读取新值。并发刷新、上限与恢复都要自行验证。

验收口径：go test ./... 的 15 条用例全部通过；不得修改测试、跳过用例或按固定输入写死返回值；只在本地实现，交付源码、测试输出和简短说明。

## 运行

```bash
go test ./...
```

## 说明

- 只使用 Go 标准库，不引入第三方依赖。
- 测试位于 `tests/test_materialized_view_refresher_test.go`，覆盖主流程与多数边界。
