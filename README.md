# batch53-go-safety-other2-01

模块路径：`gsb/batch53-go-safety-other2-01`
包名：`task`
实现文件：`export_control_gate.go`

## 题面


华东区一批工业控制器在报关前被系统误放，其中两个目的地已经在禁运清单里；同一天，同一型号物项在另一张单子上被两条分类记录判成了较低一级，最终按低级别放行。合规组复核时还发现，一张早已过期的许可例外仍被当成放行依据。问题落在模块 gsb/batch53-go-safety-other2-01 的 export_control_gate.go，需要把 ExportControlGate 修好，让每次交付都有可追溯的分类版本与裁决依据。对外接口保持：NewExportControlGate(GateConfig) *ExportControlGate、SetNow(time.Time)、RegisterItem(tenant string, spec ItemSpec) (Item, error)、ClassifyItem(tenant, itemID string, class ClassCode, jurisdiction string) (Classification, error)、SetDestinationRule(tenant, destination string, rule DestinationRule) error、RegisterLicenseException(tenant string, ex LicenseException) error、VerifyEndUser(tenant, endUser string) error、InvalidateEndUser(tenant, endUser, reason string) ([]Delivery, error)、SubmitDelivery(tenant string, req DeliveryRequest) (Delivery, error)、Adjudicate(tenant, deliveryID string) (Decision, error)、Snapshot() ([]byte, error) 与 Restore([]byte) error。

物项状态为 registered、classified，交付状态为 pending、released、denied。这批物项涉及三个租户，合规组还要求把每次裁决使用的分类版本写进记录，便于事后按版本回放。错误至少包含 ErrInvalidTenant、ErrInvalidItem、ErrItemNotFound、ErrDuplicateItem、ErrTenantCapacity、ErrPendingCapacity、ErrInvalidClass、ErrDuplicateDelivery、ErrAlreadyDecided、ErrInvalidException、ErrBadSnapshot。

需要守住的行为与边界：
1. 租户或物项编号为空必须拒绝；同租户重复登记同一物项返回 ErrDuplicateItem。
2. 物项条目数与待审交付数都按租户设硬上限，达到上限后拒绝新登记或新提交，已有记录原样保留，不得删记录腾位。
3. 未分类时分类版本为 0；每次分类生成新版本且按物项单调递增；同一物项有多条分类时按最严级别裁决，不能只看最后一条。
4. 同一交付同时命中许可例外与禁运清单时以禁运为准，不得用例外放行。
5. 许可例外只在有效期内且覆盖级别不低于物项最严分类时才能免去许可要求。
6. 物项尚未分类、最终用户或最终用途声明缺失时只能停在 pending，不能默认放行。
7. 最终用户未核验的交付同样停在 pending，补做核验后可以再次裁决。
8. 已放行或已拒绝的交付再次裁决返回 ErrAlreadyDecided；待审交付允许反复裁决。
9. 同一物项的并发交付裁决按同一分类版本串行结算，裁决结果记录当时使用的分类版本。
10. 最终用户核验被撤回时，要按交付编号追溯该用户的已放行记录，已放行状态保留并单独留痕。
11. 已放行交付保留裁决时的分类版本，之后物项分类被上调不追改已放行结果，只影响新的裁决。
12. 快照要还原分类版本、目的地规则、许可例外与交付状态，恢复后继续裁决的依据必须一致。

硬约束：同一租户的登记、分类与裁决必须串行，不能出现半新半旧的分类版本；进程重启后从快照恢复，分类版本和已裁决结果不得回退；物项条目与待审交付都受租户容量硬顶，超限拒绝而不是覆盖旧记录。快照损坏时返回 ErrBadSnapshot，不得清空现有状态。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发裁决与快照恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./... -count=1
```

## 目录说明

- `export_control_gate.go`：包 `task`，导出 `ExportControlGate` 及相关类型、错误码。
- `tests/test_export_control_gate_test.go`：15 条可见用例，包 `task`，通过 `impl "gsb/batch53-go-safety-other2-01"` 引用实现。
