# 测试与验收

## 入口

```sh
make lint        # gofmt + go vet + node --check
make unit        # 单测：Go 的 pkg/... 与 cmd/...，以及 tests/unit 的窗口用例
make coverage    # 覆盖率门禁：Go 语句 + Node 行，低于 COVERAGE_MIN（默认 80）即失败
make integration # 契约证据：tests/integration 需要 envtest（自动下载并校验 sha512）
make package     # 构建安装包与摘要
```

`make integration` 需要 kube-apiserver 与 etcd；`make envtest-assets` 按 `ENVTEST_K8S_VERSION` 下载并校验固定版本的 envtest。单测自备事实（临时目录作卷、固定令牌表与卷投影、浏览器替身），不启动 API server、不访问网络；覆盖率只按单测计，`tests/integration` 不计入分子分母。口径、命名规则与旧用例的迁移表见 `TESTING.md`。

## 取证位置

| 目录 | 判据 |
|---|---|
| `tests/integration/window-scope/` | 列表只含自己拥有的卷；偏好中的他人卷仍可读但不进列表；第二个会话只看自己的卷；浏览器侧见 `tests/unit/window/authorized-volumes.test.js` |
| `tests/integration/token-ownership/` | 关窗后令牌被拒；控制台会话 Cookie 被拒；产品产出的入口对象指向包内声明的应用；窗口声明给出默认/最小尺寸、单实例与默认状态；浏览器侧见 `tests/unit/window/token-handshake.test.js` |
| `tests/integration/volume-phases/` | 已绑定、未绑定与丢失三态可区分；不可用时 409 且原因可读；恢复后同一令牌列出卷内样本并读出原字节 |
| `tests/integration/ownership-transfer/` | 转移后原所有者列表不再含该卷且直接请求 403；新所有者列出该卷并读到样本条目与字节 |
| `tests/integration/browsing/` | 浏览取自卷的当前内容；条目字段；进入目录与返回卷根；卷根边界与卷外链接被拒且原因可读；截断标注；浏览器侧见 `tests/unit/window/browse.test.js` |
| `tests/integration/preview/` | 文本与图片预览显示内容并保持只读；不支持的类型给出原因；浏览器侧见 `tests/unit/window/preview.test.js` |
| `tests/integration/transfers/` | 上传落到浏览所在目录、进度可读且与文件总量一致；同名冲突确认前与取消后目标不变；取消与中途失败不留半份文件；缺失/不可读文件的下载被拒绝并给出原因；浏览器侧见 `tests/unit/window/transfer.test.js` |
| `tests/integration/changes/` | 重命名到已存在的名字被拒且两端条目不变；复制（含同卷内复制）成功时源端保留、目标卷出现该条目；移动到本账号的另一个卷成功时目标落位且源端移除该条目；复制到他人卷被拒；非空目录的删除先列出受影响条目与子目录数量、确认后才删除；卷根不可删除；向只读目录复制、移动与删除不可清空的树都被拒且两端不留半份结果；暂存树已含只读子目录时目录复制失败，目标卷不残留暂存条目；写不进的目标不留半份结果；浏览器侧见 `tests/unit/window/operations.test.js` |
| `tests/integration/product-install/` | 系统组件装载与卸载：窗口出现在控制面投影与窗口宿主、卸载后消失、摘要不符被拒；资产服务按签名地址返回入口文档与相对子资源；偏好数据按声明撤除，其余产品与内核对象不变 |
| `tests/integration/product-withdrawal/` | 同装程序经安装通行证撤除后，卷对象身份与 owner 不变；原所有者重开窗口仍列出并读出样本，他人不可见亦不可读 |
| `tests/integration/standalone/` | 真实进程：按环境装配后服务授权卷；SIGTERM 干净退出；被占端口以非零码失败（均带超时与清理） |
| `tests/unit/window/narrow-window.test.js` | 窄窗里的路径、视图切换、预览属性、取消上传与返回上级 |
| `tests/unit/harness.js` | 窗口单测共用的浏览器替身（文档、帧窗口、fetch 与流式应答、时钟） |

这些用例验证实现行为，不替代正式部署后的桌面验收；正式入口与测试卷验证见 README 的快速开始。
