# batch53-go-safety-vuln2-03 / parameter_precedence_auditor

模块路径：`gsb/batch53-go-safety-vuln2-03`
包名：`task`
实现文件：`parameter_precedence_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln2-03` 导入实现）

## 题面

网关迁移到三层参数处理之后，同一件商品在页面上显示的价格与下单扣款对不上，排查发现前置代理取到了查询串里的第一个值，业务处理层却用了表单里的最后一个值，报表里只留下其中一个，谁也说不清分歧发生在哪一层；另一些接口的键经过百分号编码后没有归一，风控规则整条漏配。问题集中在模块 gsb/batch53-go-safety-vuln2-03 的 parameter_precedence_auditor.go，包名 task，类型 ParameterPrecedenceAuditor，需要补齐层规则声明、请求摄入、单层解析、跨层比对、生效值裁决与解释输出。

关键方法签名保持如下：
NewParameterPrecedenceAuditor(cfg AuditConfig) *ParameterPrecedenceAuditor
DeclareLayer(rule LayerRule) error
Ingest(req Request) (string, error)
ParseLayer(reqID, layer string) (map[string]string, error)
Compare(reqID string) ([]Divergence, error)
Effective(reqID, key string) (EffectiveValue, error)
Explain(reqID string) string
State(reqID string) string
Snapshot() ([]byte, error)
Restore(data []byte) error
Stats(endpoint string) EndpointStats

需要修好的行为：
1. 层名只接受 proxy、framework、handler 三种，来源只接受 query、form、body、header，重复声明同一层或出现未知取值返回 ErrInvalidLayer；请求标识必须非空且在册内唯一，重复摄入返回 ErrInvalidRequest。
2. 层内按声明顺序解析来源，靠前来源已经取到该键时不再看后面的来源，跨层也不互相覆盖。
3. 查询串与表单按标准表单编码解析，键与值都要做百分号解码；非法转义整条请求拒绝并返回 ErrDecodeFailure。
4. 结构化正文只接受 JSON 对象，允许同名键出现多次并按出现顺序保留，取值规则与其它来源一致。
5. 头部键大小写不敏感，同名头在层内合并成一个多值列表后按层规则取首或取末；不同层各自独立取值，不跨层合并；输出键统一小写。
6. 层规则的 duplicate 只接受 first 与 last，同一来源内多个取值按该规则取一个，缺省为 first。
7. 跨层同键取值不一致时写入分歧清单，列出键、两个层名与两侧取值，按层声明顺序和键名排序，不得只保留一个值。
8. 同名参数同时出现在查询串与请求体时按层声明顺序决定先后，结果里同时保留两侧取值并标记分歧。
9. 生效值取最后声明且包含该键的层；只要任意两层取值不同，就标记为有分歧；生效值里同时保留各层取值。
10. 单请求参数条目、单个取值长度与声明层数都有硬上限，超过任意一项整条请求拒绝并返回 ErrParamLimit 或 ErrValueTooLong，不截断后继续比对。
11. 同一请求的解析按层顺序串行，重复解析同一层结果一致；并发请求之间互不影响；状态按原始、已解码、已分层、已裁决推进，首次解析进入已解码，全部声明层解析完进入已分层，比对后进入已裁决。
12. 快照保留层规则、请求、分歧与统计，恢复后已裁决的请求仍能按原结论解释；解释输出包含请求标识、state、层数与 divergences 计数，字段名固定。

硬约束：同一请求的跨层解析按层顺序串行推进，一次比对内看到的各层取值来自同一次解析；解析与比对对同一请求幂等，重复执行不得产生新的分歧记录；参数条目、单值长度、层数与快照大小都是硬上限，不允许靠追加绕过。进程重启后层规则与已裁决结论要凭快照还原。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发请求与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```
