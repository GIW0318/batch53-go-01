# batch53-go-safety-other2-04

模块路径：`gsb/batch53-go-safety-other2-04`
包名：`task`
实现文件：`dataset_license_registry.go`

## 题面


研究团队把一批公开语料加工成训练集后对外发布，许可里写明的允许用途只有内部研究，衍生数据却被标成了可用于商业再分发；另一批数据集的许可已经到期，新的使用申请仍在通过，原因是系统只看了登记时间；还有团队把两个许可条款不同的版本混在一起，谁的条款更严没人说得清。问题落在模块 gsb/batch53-go-safety-other2-04 的 dataset_license_registry.go，需要把 DatasetLicenseRegistry 修好，让许可条款、使用申请和衍生数据归属都能逐版本追溯。对外接口保持：NewDatasetLicenseRegistry(RegistryConfig) *DatasetLicenseRegistry、SetNow(time.Time)、RegisterDataset(tenant string, spec DatasetSpec) (Dataset, error)、BindLicense(tenant, datasetID, version string, terms LicenseTerms) (License, error)、ApplyUse(tenant string, req UseRequest) (Grant, error)、RegisterDerivative(tenant string, req DerivativeRequest) (Derivative, error)、RevokeLicense(tenant, datasetID, version, reason string) error、Obligations(tenant, datasetID, version string) ([]string, error)、Grants(tenant, datasetID, version string) []Grant、Snapshot() ([]byte, error) 与 Restore([]byte) error。

数据集状态为 registered、licensed、derived、revoked；许可状态为 active、revoked；使用授权状态为 active。错误至少包含 ErrInvalidTenant、ErrInvalidDataset、ErrDatasetNotFound、ErrDuplicateDataset、ErrDatasetCapacity、ErrInvalidLicense、ErrLicenseMissing、ErrLicenseBound、ErrLicenseExpired、ErrLicenseRevoked、ErrPurposeNotAllowed、ErrTerritoryNotAllowed、ErrRedistributionDenied、ErrAttributionRequired、ErrDerivationDepth、ErrBadSnapshot。

需要守住的行为与边界：
1. 租户、数据集编号或版本为空必须拒绝；同一数据集同一版本重复登记返回 ErrDuplicateDataset。
2. 租户登记的数据集版本数达到上限后拒绝新登记，已有数据集、许可与授权保持不变。
3. 未登记的数据集不能绑定许可；许可条款缺少类型、允许用途、地域或有效期不合法时返回 ErrInvalidLicense；同一版本重复绑定返回 ErrLicenseBound；许可版本从 1 起计。
4. 使用申请必须指明数据集版本，按该版本绑定的许可判定，不能按申请时刻自动切到别的版本。
5. 申请时间必须落在许可有效期内，用途与地域必须命中允许清单，否则分别拒绝。
6. 不允许再分发的许可必须拒绝再分发申请；要求署名的许可在再分发时必须提供署名，否则返回 ErrAttributionRequired。
7. 衍生数据继承上游最严条款：允许用途与地域取交集，再分发取与，署名义务取或，有效期取最早结束。
8. 衍生数据混合多个上游许可且条款冲突时，按最严结果合并，不得取宽松值放宽限制。
9. 许可到期或被撤销后新使用一律拒绝；已经登记并发布的衍生数据保留登记时的义务清单，不追改已发布内容。
10. 衍生登记必须带自己的数据集版本，衍生层级从 1 起计并有硬上限；超过上限拒绝登记，已登记的衍生数据与其许可保留。
11. 同一数据集同一许可版本的并发使用申请按该版本串行结算，授权编号唯一，许可版本一致。
12. 快照要还原许可有效期、撤销状态、授权与衍生层级，恢复后使用判定与中断前一致。

硬约束：同一数据集版本的许可绑定、使用申请与衍生登记必须串行，不能出现半新半旧的许可版本；进程重启后从快照恢复，许可有效期、撤销状态与衍生层级不得回退；数据集版本数与衍生层级都受硬上限约束，超限拒绝而不是裁剪已有记录。快照损坏时返回 ErrBadSnapshot，不得清空现有状态。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发使用与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./... -count=1
```

## 目录说明

- `dataset_license_registry.go`：包 `task`，导出 `DatasetLicenseRegistry` 及相关类型、错误码。
- `tests/test_dataset_license_registry_test.go`：15 条可见用例，包 `task`，通过 `impl "gsb/batch53-go-safety-other2-04"` 引用实现。
