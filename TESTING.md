# 测试与覆盖率

本文件交代本仓的测试口径、命名规则，以及冻结判据在代码里的取证位置。判据与编号在
`tsic/kos-design@96d119f` 的 `kos-filemanager/verification/criteria.md`；本文件不复述判据，只把每个
子项指到具体的 `路径::测试名`（Node 用用例标题）、具名集成或待运行验收。

## 单测与集成证据

| 层 | 位置 | 计入覆盖率 | 事实来源 |
|---|---|---|---|
| 单测 | `pkg/dataplane/`、`pkg/product/`、`cmd/*/`、`tests/unit/` | 是 | 自备：临时目录作卷、固定卷投影与令牌表、浏览器替身；请求经进程内 handler，不开套接字 |
| 集成证据 | `tests/integration/` | 否 | 真实 API server（envtest）、控制面写入、安装通行证、资产服务、真实进程与端口 |

`make unit` 只跑单测；`make integration` 只跑 `tests/integration`。单测不启动 API server、不访问网络、
不读集群凭据、不绑定端口、不给测试进程发信号；需要真实绑定或信号的用例只在
`tests/integration/standalone/`，其构建、探活、断言与退出都有截止，子进程只有一条等待路径。

## 覆盖率口径

- **Go：语句覆盖率**，原始计数取自 `-coverprofile`（不是 `go tool cover -func` 的四舍五入值）。
  分子/分母都是本仓自有生产包：`./pkg/... ./cmd/...`。
- **Node：行覆盖率**，原始 `LH`/`LF` 取自 lcov 报告；生产源码集是
  `git ls-files -- ':(glob)pkg/product/assets/**/*.js'`。
- 报告按**完整记录**校验：每个生产源必须恰好贡献一条 `SF:` … `end_of_record` 记录，且该记录带可计量
  的 `LH`/`LF`。缺记录、重复记录、越界记录、`LF:0`、有 `SF:` 却没有 `end_of_record`、未封口就出现新的
  `SF:`、没有 `SF:` 的 `end_of_record` 一律失败——被截断的报告不能靠完整前缀过门禁，也不会因缺记录
  缩小分母。当前生产 JS 只有 `pkg/product/assets/app.js`。
- **排除**：`tests/...`（测试本身）、`tests/integration` 的运行覆盖、非 JS 资产
  （`app.css`、`index.html`、`icon.svg` 不计行覆盖率）。本仓没有生成代码和第三方源码。
- **命令**：

  ```sh
  make coverage                 # 门禁，默认 80
  COVERAGE_MIN=95 make coverage # 换阈值；低于阈值时退出码非零
  GO_RUN='TestChanges' bash hack/coverage.sh go     # 只跑一组测试，分母不变
  NODE_NAME_PATTERN='预览' bash hack/coverage.sh node
  bash hack/coverage.sh node-check <lcov>            # 用已有报告复核源码集与阈值
  ```

## 命名

- 新增或实质改写的 Go 用例函数用 `<场景>__<可观察的预期结果>`，例如
  `TestRename__refusesATakenNameWithoutTouchingEitherEntry`。本 PR 新增/改写的实例：
  `TestRecoveredVolume__servesItsDirectoryOnTheNextRequest`、
  `TestVolumeSamples__stayReadableToTheOwnerAndHiddenFromOthers`、
  `TestClusterConfig__refusesAHostWithNeitherKubeconfigNorServiceAccount`、
  `TestClusterConfig__usesTheInjectedKubeconfigInsteadOfTheServiceAccount`、
  `TestServe__refusesToStartWithoutInjection`、`TestServe__reportsRefusedClusterCredentials`、
  `TestServe__reportsTheListenFailure`、`TestServe__stopsWhenTheContextIsCancelled`、
  `TestVolumePhases__showEachPhaseAndARecoveredVolumeServes`、
  `TestWindowScope__followsOwnershipTransfer`、`TestProcess__servesAnAuthorizedVolume`、
  `TestProcess__exitsCleanlyOnSIGTERM`、`TestProcess__reportsAnAddressAlreadyInUse`、
  `TestFileWindow__findsTheSameVolumeAndSampleAfterAPeerWithdrawal`。
- 从旧验收树只迁移目录与位置、没有改写断言的用例保留原有行为名（例如
  `TestBrowseReadsCurrentContentWithEntryFields`、`TestInstallLoadsTheWindowApplication`）。
- `tests/unit/**/*.test.js` 的用例名沿用仓库原有的中文行为描述；只移动的 Node 用例不改标题。
- 测试目录、包、文件与测试符号按承载的行为命名：`tests/integration/window-scope/`、
  `token-ownership/`、`volume-phases/`、`browsing/`、`preview/`、`transfers/`、`changes/`、
  `ownership-transfer/`、`console-window/`、`product-install/`、`product-withdrawal/`、`standalone/`。
- TC/AC 编号只出现在本文件的映射与注释的追溯里，不作为可执行名称：没有编号目录、编号包、编号文件或
  编号测试符号。

## 判据 → 取证（逐子项）

### FILE-AC-1 授权范围与入口归属

| 子项 | 取证 |
|---|---|
| 偏好中的他人卷不进列表、不被服务 | `pkg/dataplane/dataplane_test.go::TestWindowListsOnlyOwnedVolumesWithTheirStatus`；`tests/integration/window-scope/window_scope_test.go::TestWindowOpensOnTheAuthorizedScopeAndPreferences` |
| 他人卷请求被拒 | `pkg/dataplane/dataplane_test.go::TestVolumeRefusals`、`::TestVolumeSamples__stayReadableToTheOwnerAndHiddenFromOthers` |
| 窗口按授权卷、存储视图与初始路径渲染 | `tests/unit/window/authorized-volumes.test.js::"窗口按授权的卷渲染，并采用存储的网格视图与初始路径"` |
| 无卷空状态、未知视图回退、空初始路径落在卷根 | `tests/unit/window/authorized-volumes.test.js::"无授权卷时给出空状态，未知视图回退到列表，空初始路径落在卷根"` |
| 转移后新所有者列表含该卷、原所有者不含 | `tests/integration/ownership-transfer/ownership_transfer_test.go::TestWindowScope__followsOwnershipTransfer` |
| 数据面入口的目标应用是本应用 | `pkg/product/runtime_test.go::TestRuntimeTargetsThePackagedApplication`、`pkg/product/product_test.go::TestEntryNamesTheCarriedDocument`；集成 `tests/integration/product-install/install_test.go::TestInstallLoadsTheWindowApplication` |
| 失效令牌与控制台会话 Cookie 被拒 | `pkg/dataplane/dataplane_test.go::TestOnlyAnApplicationTokenIsAnIdentity`、`::TestRevokedAndForeignTokensAreRefused`、`::TestExpiredBindingIsRefused`；集成 `tests/integration/token-ownership/token_ownership_test.go::TestApplicationTokenBindsEntriesToItsOwner`；窗口侧 `tests/unit/window/token-handshake.test.js::"窗口地址缺少控制台来源时不打招呼，也不读取任何东西"`、`::"握手只认控制台来源与父窗口，数据面只用应用令牌"`、`::"失效令牌让窗口要求重开，而不是用控制台会话继续读取"` |

### FILE-AC-2 卷可用状态与可操作性

| 子项 | 取证 |
|---|---|
| 三态可区分 | `pkg/dataplane/dataplane_test.go::TestWindowListsOnlyOwnedVolumesWithTheirStatus`、`pkg/dataplane/layout_test.go::TestUnavailableReason__namesEachPhase` |
| 未绑定/丢失的浏览与操作被拒且原因可读 | `pkg/dataplane/dataplane_test.go::TestVolumeRefusals`、`pkg/dataplane/changes_test.go::TestChanges__refuseAVolumeThatCannotBeBrowsed`；集成 `tests/integration/volume-phases/volume_phases_test.go::TestVolumePhases__showEachPhaseAndARecoveredVolumeServes` |
| 恢复后下一次请求可操作、不需重开 | `pkg/dataplane/dataplane_test.go::TestRecoveredVolume__servesItsDirectoryOnTheNextRequest`（同一令牌读 `/entries` 与 `preview` 的实际内容）；集成同上的恢复段 |

### FILE-AC-3 浏览与预览

| 子项 | 取证 |
|---|---|
| 来源类型与来源可读 | `pkg/dataplane/preview_test.go::TestListing__reportsEveryEntryKindAndItsFields` |
| 一个窗口的改动被下一次浏览读到 | `pkg/dataplane/files_test.go::TestStaleVolumeObservationStillBrowsesCurrentContent`、`::TestBrowseAndPreviewAreNotCached`；集成 `tests/integration/browsing/browse_test.go::TestBrowseReadsCurrentContentWithEntryFields` |
| 窗口打开卷按初始路径浏览并渲染条目字段 | `tests/unit/window/browse.test.js::"窗口在第一个卷里按存储的初始路径浏览，两种视图都渲染条目字段"` |
| 进入目录、返回卷根与刷新都重读当前内容 | `tests/unit/window/browse.test.js::"进入目录、返回卷根与刷新都重新读取卷的当前内容"` |
| 卷外路径与卷外符号链接被拒 | `pkg/dataplane/preview_test.go::TestListing__refusesPathsItCannotBrowse`、`::TestPreview__refusesPathsItCannotRead`；集成 `tests/integration/browsing/browse_test.go::TestBrowseRefusesOutsideAndSymlinks` |
| 条目带名称、类型、大小与修改时间 | `pkg/dataplane/preview_test.go::TestListing__reportsEveryEntryKindAndItsFields`；窗口侧 `tests/unit/window/browse.test.js::"窗口在第一个卷里按存储的初始路径浏览，两种视图都渲染条目字段"` |
| 列表截断被标注 | `pkg/dataplane/preview_test.go::TestListing__marksADirectoryCutToTheBound`；集成 `tests/integration/browsing/browse_test.go::TestBrowseTruncatesAndMarksALongListing`；窗口侧 `tests/unit/window/browse.test.js::"超限目录列表被截断并标注"` |
| 窗口的越界链接与不可用路径拒绝可读、不离开当前目录 | `tests/unit/window/browse.test.js::"越界链接与不可用路径的拒绝原因可读，且不离开当前目录"` |
| 预览后内容与 mtime 不变 | `pkg/dataplane/preview_test.go::TestPreview__rendersTextWithoutChangingTheFile`、`::TestPreview__rendersAnImageAsADataURL`（解码比对原字节，并核对内容与 mtime）；集成 `tests/integration/preview/preview_test.go::TestPreviewShowsContentAndLeavesTheFileAlone` |
| 文本预览显示内容与元数据、窗口只发读取请求 | `tests/unit/window/preview.test.js::"文本预览显示内容与元数据，且窗口只发出读取请求"` |
| 图片预览以 data URL 显示 | `tests/unit/window/preview.test.js::"图片预览以 data URL 显示"` |
| 不支持的类型给出原因、不空白不下载 | `pkg/dataplane/preview_test.go::TestPreview__refusesATypeItCannotRender`、`::TestPreview__refusesPathsItCannotRead`；集成 `tests/integration/preview/preview_test.go::TestPreviewRefusesAnUnsupportedTypeWithAReason`；窗口侧 `tests/unit/window/preview.test.js::"不支持预览的类型给出原因，不出现空白页或下载"` |

### FILE-AC-4 传输

| 子项 | 取证 |
|---|---|
| 上传后内容与源一致 | `pkg/dataplane/transfer_test.go::TestUploadWritesIntoBrowsedDirectoryWithProgress`；集成 `tests/integration/transfers/transfer_test.go::TestUploadLandsInBrowsedDirectoryWithProgress` |
| 同名冲突未确认时目标不变 | `pkg/dataplane/transfer_test.go::TestUploadConflictKeepsTargetUntilConfirmed`；集成 `tests/integration/transfers/transfer_test.go::TestConflictWaitsForConfirmationAndSurvivesCancel` |
| 缺失或不可读文件的下载被拒 | `pkg/dataplane/download_test.go::TestDownload__refusesPathsItCannotServe`、`::TestDownload__refusesAnEntryItCannotRead`、`::TestDownload__refusesAVolumeItCannotOpen`；集成 `tests/integration/transfers/transfer_test.go::TestDownloadRefusesMissingAndUnreadable` |
| 进度可读且结束后与总量一致 | `pkg/dataplane/transfer_test.go::TestUploadWritesIntoBrowsedDirectoryWithProgress`；集成同上传用例 |
| 取消与中途失败无半份文件、源不变 | `pkg/dataplane/transfer_test.go::TestCancelAndFailureLeaveNoPartialFile`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__settlesAZeroByteFileAtItsTargetName`、`::TestUpload__refusesAFileThatAppearedDuringTheTransfer`、`::TestUpload__refusesAStagingAreaItCannotCreate`、`::TestUpload__refusesSessionsItCannotStart`、`::TestUpload__failsASessionWhoseStagedBytesTheHostWillNotWrite`；集成 `tests/integration/transfers/transfer_test.go::TestCancelAndMidFailureLeaveNoPartialFile` |
| 窗口上传进度与文件总量一致、结束后可读 | `tests/unit/window/transfer.test.js::"上传写入浏览所在的目录，进度在传输中可读且结束后与文件总量一致"` |
| 窗口同名文件先确认；未确认不发内容、取消后目标不变、确认后覆盖重传 | `tests/unit/window/transfer.test.js::"同名文件先确认：未确认前不发内容，取消后目标不变，确认后以覆盖会话重传"` |
| 传输期间出现的同名文件转为确认 | `tests/unit/window/transfer.test.js::"传输期间出现的同名文件转为确认，确认后以覆盖会话完成"` |
| 窗口取消进行中的上传、中途失败不留半份文件 | `tests/unit/window/transfer.test.js::"进行中的上传取消走 DELETE，中途失败给出原因，目标位置都不留半份文件"` |
| 窗口下载进度与总量一致、缺失或不可读的拒绝可读 | `tests/unit/window/transfer.test.js::"下载进度与文件总量一致，缺失或不可读文件的拒绝原因可读"` |

### FILE-AC-5 变更操作

| 子项 | 取证 |
|---|---|
| 四项操作各自生效 | `pkg/dataplane/changes_test.go::TestRename__movesTheEntryWithinItsDirectory`、`::TestCopy__reproducesAFileADirectoryTreeAndASymbolicLink`、`::TestMove__renamesWithinOneVolumeAndCopiesAcrossVolumes`、`::TestDelete__answersWhatItWouldRemoveUntilConfirmed`；集成 `tests/integration/changes/change_test.go::TestCopyAndMoveBetweenOwnVolumes`、`::TestCopyInsideOneVolumeKeepsTheSource` |
| 目标名已存在被拒且原因可读 | `pkg/dataplane/changes_test.go::TestRename__refusesATakenNameWithoutTouchingEitherEntry`、`::TestCopy__refusesConflictingAndUnreachableTargets`；集成 `tests/integration/changes/change_test.go::TestRenameRefusesAnExistingName` |
| 未确认删除不发生；确认列出条目与子目录数 | `pkg/dataplane/changes_test.go::TestDelete__answersWhatItWouldRemoveUntilConfirmed`（确认前逐文件核对整树，条目精确）；集成 `tests/integration/changes/change_test.go::TestDeleteRequiresConfirmation` |
| 卷根删除被拒 | `pkg/dataplane/changes_test.go::TestDelete__refusesTheVolumeRootAMissingEntryAndAnUnremovableTree`、`::TestRename__refusesTheVolumeRootAnInvalidNameAndAMissingEntry`；窗口侧 `tests/unit/window/operations.test.js::"卷根的删除被拒绝，原因可读且内容不变"` |
| 失败后源仍在、目标无半份结果 | `pkg/dataplane/changes_test.go::TestCopy__leavesNoHalfResultInAnUnwritableTarget`、`::TestMove__refusesASourceItCouldNotEmptyBeforeTheCopyLands`、`pkg/dataplane/changes_staging_test.go::TestSettleStagingStatesWhatStayed`、`pkg/dataplane/layout_test.go::TestUnwritableDirectory__namesTheDirectoryThatBlocksARemoval`、`::TestSourceEmptiable__refusesAMoveThatWouldLeavePartOfTheSource`；集成 `tests/integration/changes/change_test.go::TestFailedCopyLeavesNoHalfResult`、`::TestMoveThatCannotEmptyItsSourceChangesNothing`、`::TestDeleteThatCannotEmptyItsTargetChangesNothing`、`::TestFailedDirectoryCopyLeavesNoStaging` |
| 他人卷的复制目标被拒且两端不变 | `pkg/dataplane/changes_test.go::TestCopy__refusesConflictingAndUnreachableTargets` 的他人卷断言 |
| 窗口四项入口与重命名后列表换新名 | `tests/unit/window/operations.test.js::"四项操作都在条目上，重命名提交路径与新名后列表换成新名"` |
| 窗口目标名已存在显示原因并重读真实内容 | `tests/unit/window/operations.test.js::"目标名已存在时显示服务端原因并按卷的真实内容重读列表"` |
| 窗口复制的目标卷只来自授权卷列表、源端保留 | `tests/unit/window/operations.test.js::"复制的目标卷只来自授权卷列表，成功后源端条目保留"` |
| 窗口复制默认发往源卷时按复制呈现 | `tests/unit/window/operations.test.js::"复制默认发往源卷时窗口仍按复制呈现，源条目留在列表里"` |
| 窗口移动成功后源条目消失 | `tests/unit/window/operations.test.js::"移动成功后源条目从列表消失"` |
| 窗口删除先呈现影响范围、取消不发请求、确认才提交 | `tests/unit/window/operations.test.js::"删除先呈现影响范围；取消不发请求，确认后才带 confirm 提交"` |
| 窗口复制失败显示原因、源仍在、不虚构目标 | `tests/unit/window/operations.test.js::"复制失败后显示响应原因，源仍在且不虚构目标条目"` |
| 窗口确认标注截断并列出服务端条目 | `tests/unit/window/operations.test.js::"条目过多时确认标注截断，并列出服务端给出的条目"` |
| 窗口删除当前目录后回到上级、路径与列表随真实内容 | `tests/unit/window/operations.test.js::"删除当前目录后窗口回到上级目录，路径与列表都随卷的真实内容"` |

### FILE-AC-6 从授权卷到预览与传输结果

| 子项 | 取证 |
|---|---|
| 路径、选中项、传输结果可定位；不可用与不支持各有原因；不泄露他人卷 | 集成 `tests/integration/console-window/console_window_test.go::TestWindowShowsOwnVolumesAndUnboundReason`、`::TestSubdirectoryAttributesAndUnsupportedPreview`、`::TestCancelledUploadLeavesTargetEmpty`；窗口侧 `tests/unit/window/narrow-window.test.js::"尚未绑定的卷在窗口中给出原因，窗口只渲染数据面给出的授权卷"`、`::"同一卷内切换列表与图块保留目录路径，预览给出路径与属性"`、`::"不支持预览的文件给出原因与属性，不自动下载"`、`::"取消上传后传输显示已取消，目录里没有目标文件"`、`::"从子目录经路径栏返回上级，卷与根目录内容保持"` |

### FILE-AC-7 程序退场不撤除授权卷中的文件

| 子项 | 承担方 | 取证 |
|---|---|---|
| 程序卸载后同一已绑定卷仍可打开 | 本仓数据面 + 卷投影；卸载动作归 kosd/应用商店 | 集成 `tests/integration/product-withdrawal/withdrawal_test.go::TestFileWindow__findsTheSameVolumeAndSampleAfterAPeerWithdrawal`（同装组件经安装通行证撤除后，重开窗口在 `/files/window` 找到 `bound-data` 且 `canBrowse`，再读同一样本） |
| 样本内容不变 | 本仓数据面 | `pkg/dataplane/dataplane_test.go::TestVolumeSamples__stayReadableToTheOwnerAndHiddenFromOthers`；集成同上（字节与 mtime 不变） |
| 无权账号不因卸载得到访问权 | 本仓数据面 | 单测同上（窗口不含、`/entries` 与 `preview` 均 403 `volume_unauthorized`）；集成同上 |
| 真实商店卸载 → 重登 → 两账号读取/拒绝 | kosd/应用商店 + 运行验收 | **待运行验收**：`verification/uat.md` FILE-TC-uat-05（`FILE-SCN` 卸载程序后打开保留卷）。本仓夹具不含商店会话，不用集成绿灯替代 |

## 旧验收项 → 现在的取证

旧验收项指本仓迁移前的 `tests/acceptance/**`、`tests/shell/harness.js` 与其在文档、Makefile、
`package.json` 里的调用。下表的取证名与上一节一致，不再按文件或组汇总。

| 旧项 | 设计编号 | 现在的取证 | 分类 |
|---|---|---|---|
| `tests/acceptance/FILE-TC-1/tc1_test.go` | FILE-AC-1、FILE-TC-1 | `pkg/dataplane/dataplane_test.go::TestWindowListsOnlyOwnedVolumesWithTheirStatus`、`pkg/dataplane/dataplane_test.go::TestWindowServesDeclaredPreferences`、`tests/integration/window-scope/window_scope_test.go::TestWindowOpensOnTheAuthorizedScopeAndPreferences` | 已实现 |
| `tests/acceptance/FILE-TC-1/shell.test.js` | FILE-TC-1 的窗口侧 | `tests/unit/window/authorized-volumes.test.js::"窗口按授权的卷渲染，并采用存储的网格视图与初始路径"`、`tests/unit/window/authorized-volumes.test.js::"无授权卷时给出空状态，未知视图回退到列表，空初始路径落在卷根"` | 已实现 |
| `tests/acceptance/FILE-TC-2/tc2_test.go` | FILE-AC-1、FILE-TC-2 | `pkg/dataplane/dataplane_test.go::TestOnlyAnApplicationTokenIsAnIdentity`、`pkg/dataplane/dataplane_test.go::TestRevokedAndForeignTokensAreRefused`、`pkg/dataplane/dataplane_test.go::TestExpiredBindingIsRefused`、`pkg/dataplane/access_test.go::TestBearerShapeIsCheckedBeforeVerification`、`pkg/dataplane/access_test.go::TestOriginAndPreflight`、`pkg/dataplane/verifier_test.go::TestWindowVerification__mapsControlPlaneAnswers`、`pkg/product/runtime_test.go::TestRuntimeTargetsThePackagedApplication`、`tests/integration/token-ownership/token_ownership_test.go::TestApplicationTokenBindsEntriesToItsOwner` | 已实现 |
| `tests/acceptance/FILE-TC-2/shell.test.js` | FILE-TC-2 的窗口侧 | `tests/unit/window/token-handshake.test.js::"窗口地址缺少控制台来源时不打招呼，也不读取任何东西"`、`tests/unit/window/token-handshake.test.js::"握手只认控制台来源与父窗口，数据面只用应用令牌"`、`tests/unit/window/token-handshake.test.js::"失效令牌让窗口要求重开，而不是用控制台会话继续读取"` | 已实现 |
| `tests/acceptance/FILE-TC-3/tc3_test.go` | FILE-AC-2、FILE-TC-3 | `pkg/dataplane/dataplane_test.go::TestWindowListsOnlyOwnedVolumesWithTheirStatus`、`pkg/dataplane/dataplane_test.go::TestVolumeRefusals`、`pkg/dataplane/dataplane_test.go::TestRecoveredVolume__servesItsDirectoryOnTheNextRequest`、`pkg/dataplane/layout_test.go::TestUnavailableReason__namesEachPhase`、`tests/integration/volume-phases/volume_phases_test.go::TestVolumePhases__showEachPhaseAndARecoveredVolumeServes` | 已实现 |
| `tests/acceptance/FILE-TC-4/tc4_test.go` | FILE-AC-3、FILE-TC-4 | `pkg/dataplane/preview_test.go::TestListing__reportsEveryEntryKindAndItsFields`、`pkg/dataplane/preview_test.go::TestListing__marksADirectoryCutToTheBound`、`pkg/dataplane/preview_test.go::TestListing__refusesPathsItCannotBrowse`、`pkg/dataplane/files_test.go::TestStaleVolumeObservationStillBrowsesCurrentContent`、`pkg/dataplane/files_test.go::TestBrowseAndPreviewAreNotCached`、`tests/integration/browsing/browse_test.go::TestBrowseReadsCurrentContentWithEntryFields`、`tests/integration/browsing/browse_test.go::TestBrowseRefusesOutsideAndSymlinks`、`tests/integration/browsing/browse_test.go::TestBrowseTruncatesAndMarksALongListing` | 已实现 |
| `tests/acceptance/FILE-TC-4/shell.test.js` | FILE-TC-4 的窗口侧 | `tests/unit/window/browse.test.js::"窗口在第一个卷里按存储的初始路径浏览，两种视图都渲染条目字段"`、`tests/unit/window/browse.test.js::"进入目录、返回卷根与刷新都重新读取卷的当前内容"`、`tests/unit/window/browse.test.js::"超限目录列表被截断并标注"`、`tests/unit/window/browse.test.js::"越界链接与不可用路径的拒绝原因可读，且不离开当前目录"` | 已实现 |
| `tests/acceptance/FILE-TC-5/tc5_test.go` | FILE-AC-3、FILE-TC-5 | `pkg/dataplane/preview_test.go::TestPreview__rendersTextWithoutChangingTheFile`、`pkg/dataplane/preview_test.go::TestPreview__rendersAnImageAsADataURL`、`pkg/dataplane/preview_test.go::TestPreview__marksTextCutToTheBound`、`pkg/dataplane/preview_test.go::TestPreview__refusesAnImagePastTheBound`、`pkg/dataplane/preview_test.go::TestPreview__refusesATypeItCannotRender`、`pkg/dataplane/preview_test.go::TestPreview__rendersInvalidUTF8WithReplacementCharacters`、`pkg/dataplane/preview_test.go::TestPreview__refusesPathsItCannotRead`、`tests/integration/preview/preview_test.go::TestPreviewShowsContentAndLeavesTheFileAlone`、`tests/integration/preview/preview_test.go::TestPreviewRefusesAnUnsupportedTypeWithAReason` | 已实现 |
| `tests/acceptance/FILE-TC-5/shell.test.js` | FILE-TC-5 的窗口侧 | `tests/unit/window/preview.test.js::"文本预览显示内容与元数据，且窗口只发出读取请求"`、`tests/unit/window/preview.test.js::"图片预览以 data URL 显示"`、`tests/unit/window/preview.test.js::"不支持预览的类型给出原因，不出现空白页或下载"` | 已实现 |
| `tests/acceptance/FILE-TC-6/tc6_test.go` | FILE-AC-4、FILE-TC-6 | `pkg/dataplane/transfer_test.go::TestUploadWritesIntoBrowsedDirectoryWithProgress`、`pkg/dataplane/transfer_test.go::TestUploadConflictKeepsTargetUntilConfirmed`、`pkg/dataplane/transfer_test.go::TestCancelAndFailureLeaveNoPartialFile`、`pkg/dataplane/transfer_test.go::TestUploadRefusesUnsafeNamesAndStagingTargets`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__settlesAZeroByteFileAtItsTargetName`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__refusesAFileThatAppearedDuringTheTransfer`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__refusesAStagingAreaItCannotCreate`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__refusesSessionsItCannotStart`、`pkg/dataplane/transfer_boundary_test.go::TestUpload__failsASessionWhoseStagedBytesTheHostWillNotWrite`、`pkg/dataplane/transfer_boundary_test.go::TestTransfers__answerSessionsThatHaveSettledOrBelongElsewhere`、`pkg/dataplane/download_test.go::TestDownload__streamsTheFileWithItsDeclaredTotals`、`pkg/dataplane/download_test.go::TestDownload__refusesPathsItCannotServe`、`pkg/dataplane/download_test.go::TestDownload__refusesAnEntryItCannotRead`、`pkg/dataplane/download_test.go::TestDownload__refusesAVolumeItCannotOpen`、`tests/integration/transfers/transfer_test.go::TestUploadLandsInBrowsedDirectoryWithProgress`、`tests/integration/transfers/transfer_test.go::TestConflictWaitsForConfirmationAndSurvivesCancel`、`tests/integration/transfers/transfer_test.go::TestCancelAndMidFailureLeaveNoPartialFile`、`tests/integration/transfers/transfer_test.go::TestDownloadRefusesMissingAndUnreadable` | 已实现 |
| `tests/acceptance/FILE-TC-6/shell.test.js` | FILE-TC-6 的窗口侧 | `tests/unit/window/transfer.test.js::"上传写入浏览所在的目录，进度在传输中可读且结束后与文件总量一致"`、`tests/unit/window/transfer.test.js::"同名文件先确认：未确认前不发内容，取消后目标不变，确认后以覆盖会话重传"`、`tests/unit/window/transfer.test.js::"传输期间出现的同名文件转为确认，确认后以覆盖会话完成"`、`tests/unit/window/transfer.test.js::"进行中的上传取消走 DELETE，中途失败给出原因，目标位置都不留半份文件"`、`tests/unit/window/transfer.test.js::"下载进度与文件总量一致，缺失或不可读文件的拒绝原因可读"` | 已实现 |
| `tests/acceptance/FILE-TC-7/tc7_test.go` | FILE-AC-5、FILE-TC-7 | `pkg/dataplane/changes_test.go::TestRename__movesTheEntryWithinItsDirectory`、`pkg/dataplane/changes_test.go::TestRename__refusesATakenNameWithoutTouchingEitherEntry`、`pkg/dataplane/changes_test.go::TestRename__refusesTheVolumeRootAnInvalidNameAndAMissingEntry`、`pkg/dataplane/changes_test.go::TestCopy__reproducesAFileADirectoryTreeAndASymbolicLink`、`pkg/dataplane/changes_test.go::TestCopy__refusesConflictingAndUnreachableTargets`、`pkg/dataplane/changes_test.go::TestCopy__refusesAnEntryThatIsNotAFileOrDirectory`、`pkg/dataplane/changes_test.go::TestCopy__leavesNoHalfResultInAnUnwritableTarget`、`pkg/dataplane/changes_test.go::TestMove__renamesWithinOneVolumeAndCopiesAcrossVolumes`、`pkg/dataplane/changes_test.go::TestMove__refusesASourceItCouldNotEmptyBeforeTheCopyLands`、`pkg/dataplane/changes_test.go::TestDelete__answersWhatItWouldRemoveUntilConfirmed`、`pkg/dataplane/changes_test.go::TestDelete__refusesTheVolumeRootAMissingEntryAndAnUnremovableTree`、`pkg/dataplane/changes_test.go::TestDelete__confirmationListsAtMostTheListingBound`、`pkg/dataplane/changes_test.go::TestChanges__refuseAVolumeThatCannotBeBrowsed`、`pkg/dataplane/changes_staging_test.go::TestSettleStagingStatesWhatStayed`、`pkg/dataplane/layout_test.go::TestUnwritableDirectory__namesTheDirectoryThatBlocksARemoval`、`pkg/dataplane/layout_test.go::TestSourceEmptiable__refusesAMoveThatWouldLeavePartOfTheSource`、`tests/integration/changes/change_test.go::TestRenameRefusesAnExistingName`、`tests/integration/changes/change_test.go::TestCopyAndMoveBetweenOwnVolumes`、`tests/integration/changes/change_test.go::TestDeleteRequiresConfirmation`、`tests/integration/changes/change_test.go::TestFailedCopyLeavesNoHalfResult`、`tests/integration/changes/change_test.go::TestCopyInsideOneVolumeKeepsTheSource`、`tests/integration/changes/change_test.go::TestMoveThatCannotEmptyItsSourceChangesNothing`、`tests/integration/changes/change_test.go::TestDeleteThatCannotEmptyItsTargetChangesNothing`、`tests/integration/changes/change_test.go::TestFailedDirectoryCopyLeavesNoStaging` | 已实现 |
| `tests/acceptance/FILE-TC-7/shell.test.js` | FILE-TC-7 的窗口侧 | `tests/unit/window/operations.test.js::"四项操作都在条目上，重命名提交路径与新名后列表换成新名"`、`tests/unit/window/operations.test.js::"目标名已存在时显示服务端原因并按卷的真实内容重读列表"`、`tests/unit/window/operations.test.js::"复制的目标卷只来自授权卷列表，成功后源端条目保留"`、`tests/unit/window/operations.test.js::"复制默认发往源卷时窗口仍按复制呈现，源条目留在列表里"`、`tests/unit/window/operations.test.js::"移动成功后源条目从列表消失"`、`tests/unit/window/operations.test.js::"删除先呈现影响范围；取消不发请求，确认后才带 confirm 提交"`、`tests/unit/window/operations.test.js::"卷根的删除被拒绝，原因可读且内容不变"`、`tests/unit/window/operations.test.js::"复制失败后显示响应原因，源仍在且不虚构目标条目"`、`tests/unit/window/operations.test.js::"条目过多时确认标注截断，并列出服务端给出的条目"`、`tests/unit/window/operations.test.js::"删除当前目录后窗口回到上级目录，路径与列表都随卷的真实内容"` | 已实现 |
| `tests/acceptance/FILE-TC-8/tc8_test.go` | FILE-AC-1、FILE-TC-8 | `tests/integration/ownership-transfer/ownership_transfer_test.go::TestWindowScope__followsOwnershipTransfer`（转移后新所有者读到条目与样本字节，原所有者列表不含且直接请求 403） | 已实现 |
| `tests/acceptance/FILE-TC-9/tc9_test.go` | FILE-AC-6、FILE-TC-9 | `tests/integration/console-window/console_window_test.go::TestWindowShowsOwnVolumesAndUnboundReason`、`tests/integration/console-window/console_window_test.go::TestSubdirectoryAttributesAndUnsupportedPreview`、`tests/integration/console-window/console_window_test.go::TestCancelledUploadLeavesTargetEmpty` | 已实现 |
| `tests/acceptance/FILE-TC-9/shell.test.js` | FILE-TC-9 的窗口侧 | `tests/unit/window/narrow-window.test.js::"尚未绑定的卷在窗口中给出原因，窗口只渲染数据面给出的授权卷"`、`tests/unit/window/narrow-window.test.js::"同一卷内切换列表与图块保留目录路径，预览给出路径与属性"`、`tests/unit/window/narrow-window.test.js::"不支持预览的文件给出原因与属性，不自动下载"`、`tests/unit/window/narrow-window.test.js::"取消上传后传输显示已取消，目录里没有目标文件"`、`tests/unit/window/narrow-window.test.js::"从子目录经路径栏返回上级，卷与根目录内容保持"` | 已实现 |
| `tests/acceptance/KOSD-TC-155/` | `KOSD-AC-72 → KOSD-TC-155`（冻结 `kosd/verification/extensions.md:253`）；契约 KOSD-C-17、KOSD-C-18、KOSD-C-73 | 本仓证据（只覆盖本产品）：`tests/integration/product-install/install_test.go::TestInstallLoadsTheWindowApplication`、`tests/integration/product-install/install_test.go::TestInstallRefusesADigestMismatch`、`tests/integration/product-install/assets_test.go::TestInstalledWindowServesItsAssets`、`pkg/product/product_test.go::TestPackageIsVerifiableAndCarriesTheDeclaration`、`pkg/product/product_test.go::TestAppManifestSatisfiesTheWindowContract`、`pkg/product/product_test.go::TestDeclarationNamesThePreferencesAndReadScope`、`pkg/product/product_test.go::TestEntryNamesTheCarriedDocument`、`pkg/product/product_test.go::TestAppJSONCarriesTheBackend`、`pkg/product/runtime_test.go::TestEntryMustNameACarriedAsset`、`pkg/product/runtime_test.go::TestOriginIsTheEntryOrigin`。跨仓证据：控制面安装/撤除与系统组件状态归 kosd 的 KOSD-TC-155，本仓夹具不代替全系统装载或保留卷验收 | 已实现（本产品部分） |
| `tests/acceptance/fixtures/fixtures.go` | — | 集成夹具，随目录迁到 `tests/integration/fixtures/` | 保留（不计覆盖） |
| `tests/shell/harness.js` | — | 单测 `tests/unit/harness.js`：窗口单测共用的浏览器替身 | 已实现 |
| `cmd/kos-filemanager-dataplane/main_test.go` 的进程用例 | FILE-AC-1、KOSD-C-75 | 单测 `cmd/kos-filemanager-dataplane/main_test.go::TestServe__refusesToStartWithoutInjection`、`cmd/kos-filemanager-dataplane/main_test.go::TestServe__reportsRefusedClusterCredentials`、`cmd/kos-filemanager-dataplane/main_test.go::TestServe__reportsTheListenFailure`、`cmd/kos-filemanager-dataplane/main_test.go::TestServe__stopsWhenTheContextIsCancelled`；凭证决定 `pkg/dataplane/credentials_test.go::TestClusterConfig__refusesAHostWithNeitherKubeconfigNorServiceAccount`、`pkg/dataplane/credentials_test.go::TestClusterConfig__usesTheInjectedKubeconfigInsteadOfTheServiceAccount`；真实进程 `tests/integration/standalone/standalone_test.go::TestProcess__servesAnAuthorizedVolume`、`tests/integration/standalone/standalone_test.go::TestProcess__exitsCleanlyOnSIGTERM`、`tests/integration/standalone/standalone_test.go::TestProcess__reportsAnAddressAlreadyInUse` | 已实现（拆分） |
| 无对应旧项 | FILE-AC-7、FILE-TC-10 | 见上一节的拆分与待运行验收 | 部分已实现；UAT 待运行 |

## 清理

基线 `b198c78` 与候选的完整提交用同一条检索：

```sh
git grep -n 'tests/acceptance\|tests/shell\|make acceptance\|js-test'
git ls-files | grep -E 'tests/(acceptance|shell)/'
```

| 项 | 基线 `b198c78` | 候选 |
|---|---|---|
| 命中总数 | 43 | 35 |
| 其中 `TESTING.md` 的历史旧项说明与命令 | 0 | 23 |
| 其中 `github.com/tsic404/kosd/tests/acceptance/harness` 外部导入 | 11 | 12 |
| 其中仓内旧目录、旧文件、`make acceptance`/`make js-test`、`package.json` 旧脚本 | 32 | 0 |
| `git ls-files` 的旧目录 | 20 个文件 | 0 |

候选剩余的 12 条外部导入来自 `tests/integration/` 的 11 个用例包与夹具包（比基线多一处
`product-withdrawal`）；`kosd` 的锁定版本里该包就叫这个名字，改名需在 `kosd` 侧先行。本文件的
历史旧项列是追溯，不是可执行入口；计数随本文件版本变化，复核时以同一提交重跑上面的命令为准。

## 先前评审与清理的关系

本单要求「映射经评审确认后再清理」。本仓没有此前评审确认映射的链接；清理随本 PR 提交，等本 PR 的
映射与清理记录由审查接受。此前的表述不得读作「清理前已获评审确认」。
