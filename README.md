# batch53-go-data-analysis-01

模块路径：`gsb/batch53-go-data-analysis-01`
包名：`task`
源文件：`schema_compat_gate.go`

## 题面

数据集平台切到新的 schema 登记流程后，报表侧连续报出三类事故：老字段改名后历史任务全部报字段不存在；把一个整数列放宽成浮点后新版本反而被拒绝；同一个数据集在发布窗口里出现两个活跃版本，读写方拿到的字段集合对不上。请修复 gsb/batch53-go-data-analysis-01 的 schema_compat_gate.go 里的 SchemaCompatGate，让版本链、别名解析和兼容裁决重新自洽。

对外接口保持如下签名：NewSchemaCompatGate(limits GateLimits) *SchemaCompatGate；RegisterDataset(dataset string) error；SubmitCandidate(v SchemaVersion) (string, error)；Validate(dataset, version string, dir CompatDirection) error；Publish(dataset, version string) error；Retire(dataset, version string) error；ActiveVersion(dataset string) (string, bool)；ResolveField(dataset, version, name string) (string, bool, error)；Compare(dataset, from, to string) (SchemaDiff, error)；Status(dataset, version string) (VersionStatus, bool)；FillDefaults(dataset, version string, record map[string]string) (map[string]string, error)；Versions(dataset string) []string；Snapshot() ([]byte, error)；Restore([]byte) error。差异清单按字段名稳定排序，版本列表按登记顺序返回。

需要同时满足的边界如下。1. 数据集名为空或全空白时拒绝登记，重复登记返回 ErrDatasetExists。2. 同一数据集同一时间只允许一个未发布的候选版本，后到的提交返回冲突，版本链保持不变。3. 版本号在同一数据集内唯一，重复版本号必须拒绝。4. 数据集首个版本没有可比基线，两个方向的校验都直接通过；草稿版本未通过校验不得发布；发布已校验版本时，旧活跃版本转为已退役。5. 同一数据集同时只能有一个活跃版本，已退役版本不能再被发布为活跃。6. 读方向校验中字段类型只能放宽不能收窄，整数放宽为浮点是兼容，反向收窄一律返回 ErrIncompatibleRead。7. 写方向校验中改名字段必须能沿别名解析回同一字段，缺少别名时返回 ErrIncompatibleWrite。8. 别名只能指向同名字段的最终名称；两个字段声明同一别名或别名成环时整份候选被拒绝，已登记版本保持原样，分别返回 ErrAliasAmbiguous 与 ErrAliasCycle。9. 新增必填字段必须声明默认值，未声明默认值的候选在两个方向都不通过。10. 同一字段经历两次改名后，按最早版本的名字仍要能沿别名链解析到当前字段。11. 已退役版本仍可按历史版本号读取，但不能作为新的写入目标。12. 每个数据集的版本数、单版本字段数、单字段别名数都有上限，达到上限时拒绝新候选并保留现有版本，不做静默淘汰，返回 ErrLimitExceeded。

硬约束还有三条：并发提交同一数据集的候选版本时按登记序号先到先得，只能有一个成功；快照必须包含版本链、别名关系和活跃指针，恢复时若快照里的活跃版本已被后续登记占用则整体拒绝，不能部分改写；候选被拒绝时不得留下半条版本记录。并发与恢复都要自行验证。

验收口径：go test ./... 的 15 条用例全部通过；不得修改测试、跳过用例或按固定输入写死返回值；只在本地实现，交付源码、测试输出和简短说明。

## 运行

```bash
go test ./...
```

## 说明

- 只使用 Go 标准库，不引入第三方依赖。
- 测试位于 `tests/test_schema_compat_gate_test.go`，覆盖主流程与多数边界。
