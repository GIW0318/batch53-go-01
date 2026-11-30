# batch53-go-safety-other2-02

模块路径：`gsb/batch53-go-safety-other2-02`
包名：`task`
实现文件：`vendor_assurance_ledger.go`

## 题面


某整车厂季度复核时发现，两家关键供应商的证据已经过期三个月，采购系统仍按旧结论放行新订单；另一家供应商新接入的二级分包商没有进入评估范围，总部结论却被直接沿用到整条分包链。更麻烦的是，同一供应商的审计报告明确写着重度缺陷，一份渗透测试报告却判为通过，系统没有按最弱一项收敛结论。问题落在模块 gsb/batch53-go-safety-other2-02 的 vendor_assurance_ledger.go，需要把 VendorAssuranceLedger 修好，让供应商结论、证据有效期和分包链能够互相追溯。对外接口保持：NewVendorAssuranceLedger(LedgerConfig) *VendorAssuranceLedger、SetNow(time.Time)、RegisterVendor(tenant string, spec VendorSpec) (Vendor, error)、SetTier(tenant, vendorID string, tier Tier) error、SubmitEvidence(tenant, vendorID string, ev Evidence) (Evidence, error)、Assess(tenant, vendorID string) (Assessment, error)、RegisterSubcontractor(tenant, vendorID string, spec SubcontractorSpec) (Subcontractor, error)、DueForReassessment(tenant string, at time.Time) []string、RegisterContract(tenant, vendorID, contractID string) (Contract, error)、RenewContract(tenant, contractID string, at time.Time) error、ProcurementAllowed(tenant, vendorID string, at time.Time) (bool, error)、Snapshot() ([]byte, error) 与 Restore([]byte) error。

供应商状态为 registered、assessing、approved、expired、rejected，结论为 pass、conditional、fail。错误至少包含 ErrInvalidTenant、ErrInvalidVendor、ErrVendorNotFound、ErrDuplicateVendor、ErrVendorCapacity、ErrInvalidTier、ErrInvalidEvidence、ErrDuplicateEvidence、ErrEvidenceCapacity、ErrSubcontractorDepth、ErrNotApproved、ErrBadSnapshot。

需要守住的行为与边界：
1. 租户或供应商编号为空必须拒绝；同租户重复登记返回 ErrDuplicateVendor。
2. 租户供应商条目达到上限后拒绝新登记，已有供应商、证据与评估记录保持不变。
3. 分级只接受有效档位；证据的等级、编号与类型不合法要拒绝，同一供应商证据份数达到上限后拒绝新增，已有证据继续参与结论。
4. 同一供应商的多份证据按最弱一项决定整体结论；任一份证据过期都按失败处理；评估结论要记录起决定作用的那份证据编号，首次评估版本从 1 起。
5. 分包商没有给出评估结论时，上游供应商最多只能判为有条件通过，不得直接沿用总部结论判通过。
6. 证据到期到重新评估完成之间按配置的宽限期处理：宽限期内只允许已登记合同续签，新采购仍然拒绝；宽限期外续签也要拒绝。
7. 同一供应商编号在不同租户下互不可见，评估结论与证据不得跨租户复用。
8. 已通过供应商才允许新采购；证据过期后新采购一律拒绝，但已登记合同按登记时的结论继续有效。
9. 分包链层级有硬上限，超过上限拒绝登记，已经登记的链路与结论保留。
10. 证据到期或分包链发生变更都要进入待重新评估清单；重新评估完成后该供应商从清单移除。
11. 同一供应商的并发评估与分包变更按同一结论版本串行结算，结论不变时版本不得递增。
12. 快照要还原证据有效期、结论版本与分包链，恢复后重新评估和采购判定与中断前一致。

硬约束：供应商、证据、分包链与合同都按租户隔离，同一租户内的评估与分包变更必须串行；进程重启后从快照恢复，证据有效期与结论版本不得回退，已登记合同不能丢失；供应商条目、证据份数与分包层级都受硬上限约束，超限拒绝而不是挤压已有记录。快照损坏时返回 ErrBadSnapshot，不得清空当前状态。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发评估与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./... -count=1
```

## 目录说明

- `vendor_assurance_ledger.go`：包 `task`，导出 `VendorAssuranceLedger` 及相关类型、错误码。
- `tests/test_vendor_assurance_ledger_test.go`：15 条可见用例，包 `task`，通过 `impl "gsb/batch53-go-safety-other2-02"` 引用实现。
