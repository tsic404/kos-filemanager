# kos-filemanager

KOS 系统应用：授权卷内的文件浏览与传输。窗口在授权卷内提供浏览、预览、上传、下载、重命名、复制、移动与删除；数据面是本产品自己的独立服务。

- 设计：`tsic/kos-design` 仓的 `kos-filemanager/`（范围、契约、验收、决策记录）。

## 边界

- 数据面只服务授权卷：卷的授权取所有者（`KOSD-C-60`），偏好不扩大授权（`FILE-C-1`）。
- 数据面只接受窗口实例的应用令牌，不使用控制台会话 Cookie，也不接受集群凭据（`KOSD-C-75`、`KOSD-F-9`）。
- 卷的生命周期、所有者与入口归属由 kosd 承载；本产品不管理卷、不创建 PVC，不提供通用文件读写接口（`KOSD-NG-10`）。
- 装载与卸载走扩展包的同一条通道，没有专用安装路径（`KOSD-C-17`）。
- 目标名占用与落位之间不是原子的：并发窗口在这两步之间创建同名条目时会被替换；普通文件可用 `link(2)` 消除这段窗口，目录没有无覆盖的原语，因此统一按顺序判定处理（`FILE-C-5`）。

## 快速开始

### 系统内入口

前置：

- KOS 系统已安装 kosd 与 kos-dashboard。
- 账号至少有一个 `Bound` 的卷；卷目录已按数据面的部署方式挂载到 `KOS_FILEMANAGER_VOLUME_ROOT/<namespace>/<name>`。
- 数据面已按 [部署与发行](docs/ops/deploy.md) 独立运行，窗口宿主能访问它的地址。

1. 构建安装包：

   ```sh
   make package
   ```

   产出 `dist/kos-filemanager-<version>.tar.gz` 与同名 `.digest`。

   合入 `main` 或推送 `v*` 标签后，CI 的 `publish` 作业把同一包与 `.digest` 发布到 `ghcr.io/tsic404/kos-filemanager`（标签 `main`、`sha-<提交短码>` 或标签名），可用 `oras pull ghcr.io/tsic404/kos-filemanager:<tag>` 取回。

2. 把包放到控制面节点的 `/var/lib/kosd/packages`，按包摘要创建 `SystemComponent`：

   ```yaml
   apiVersion: kos.tsic.top/v1beta1
   kind: SystemComponent
   metadata:
     name: kos-filemanager
     labels:
       managed-by: kosd
   spec:
     package:
       reference: kos-filemanager-<version>.tar.gz
       digest: sha256:<包摘要>
   ```

   `managed-by: kosd` 是必需的接管标记（kosd 的 `pkg/write/writer.go` 里 `ManagedByValue`）：缺该标签时控制面不把这个对象视为自己管理的组件，对象创建成功也不代表包被装载，窗口不会进入 `/api/v1/apps`。

   依次确认四件事，它们互不替代：组件 `status.phase=Ready`（`kubectl -n kos-system get systemcomponent kos-filemanager -o jsonpath='{.status.phase}'`；`Degraded` 与 `Unavailable` 都不算就绪）；应用出现在控制面投影 `/api/v1/apps`，且其 HTTPS origin 与控制台 origin 不同、被窗口宿主允许；窗口真正打开并完成握手，窗口实例令牌表已发布；窗口内的授权卷能读出真实目录。只看到投影、只打开页壳或数据面进程已启动，都不算窗口可用。

3. 从桌面开始菜单打开文件管理。窗口显示本账号的授权卷；打开卷后看到真实目录条目。只构建成功、只看到静态页壳、数据面进程已启动，都不是这个终点。

   **本次完整安装后从桌面看到授权卷与真实目录这一步未验证**：本次只独立运行了数据面并核对传输字节（见下），没有可登录的桌面会话去复现系统入口。要复现，需要已装载本扩展包的控制面、就绪的组件、可达的窗口宿主与数据面地址、已发布的窗口实例令牌表，以及一个 `Bound` 的授权卷。

### 用自有测试卷验证上传、下载与清理

以下步骤使用合成文件、一次性测试令牌和本轮独占的资源，不连接控制台会话，也不使用生产数据。前提是**没有其他写入者**的可丢弃本机环境（专用容器或一次性 VM）；**第 1、2 步与第 4–7 步在同一个终端 B 执行；第 3 步另开终端 A**。

**边界（必须遵守）：** 在**本轮独占、没有其他写入者的可丢弃本机环境**（专用容器或一次性 VM）里执行；只使用本轮新建的一次性测试集群/测试 kubeconfig；命名空间、卷目录和临时根都以本轮 ID 命名，命名空间带 `smoke-round` 标记。回收是**手动、显式**的：数据面在终端 A `Ctrl-C` 退出后按「收尾清理」删本轮命名空间与私有目录；标记、令牌或账本不符的一律不删、提示人工核对。**绝不转用集群里已有的真实 `Bound` 卷**，也不删除不属于本轮的命名空间或本地目录。不要在共享或生产集群上执行。

前置：一个可丢弃的、带 KOS `Volume` CRD 的 Kubernetes API，以及指向它的测试 kubeconfig。用同一份测试 kubeconfig 显式传给每条 `kubectl`（`--kubeconfig`），不要依赖当前上下文。

本轮需要的权限：命名空间 `create`、`get`、`delete`（归属标记随创建写入，不需要 `patch`；删除用 `--wait=false`，所以也不需要 `watch`）；`volumes.kos.tsic.top` 的 `create` 与 `get`（第 1 步的就绪检查与数据面都按名称读卷；窗口投影 `/files/window` 还会 `list`，本流程不打开窗口）；`volumes.kos.tsic.top/status` 的 `get` 与 `patch`（`kubectl patch --subresource=status` 会先读子资源再写，只动状态、不给整个卷对象 `patch`）。

1. **终端 B** 先检查路径是否空闲并留下本轮记录，再创建带标记的命名空间、私有根与测试卷：

   ```sh
   set -eu
   KFM_KC=/path/to/disposable-test.kubeconfig   # 指向一次性测试集群，按你的环境生成
   KFM_ID="$(date +%s)-$$"                      # 本轮 ID；再跑一次会得到不同的值
   KFM_NS="kfm-smoke-$KFM_ID"
   KFM_RUN="/tmp/kfm-smoke-$KFM_ID"             # 本轮私有根，仅当前用户可读写
   KFM_REC="/tmp/kfm-smoke-$KFM_ID.record"      # 记录「本轮创建成功」的账本
   # 目录或账本已存在就停：保留它们，此时还没有写账本、集群对象或目录
   if [ -e "$KFM_RUN" ]; then echo "目录 $KFM_RUN 已存在：不属于本轮，保留它"; exit 1; fi
   if [ -e "$KFM_REC" ]; then echo "账本 $KFM_REC 已存在：不覆盖，停止"; exit 1; fi
   # 把恢复要用的记录留在输出里；清理段只按这几个值操作
   printf 'KFM_ID=%s\nKFM_RUN=%s\nKFM_NS=%s\n' "$KFM_ID" "$KFM_RUN" "$KFM_NS"
   # 命名空间创建时就带归属标记，不依赖后续 patch
   kubectl --kubeconfig "$KFM_KC" create -f - <<NS \
     || { echo "命名空间 $KFM_NS 已存在：不属于本轮，停止"; exit 1; }
   apiVersion: v1
   kind: Namespace
   metadata:
     name: $KFM_NS
     labels:
       kos.tsic.top/smoke-round: "$KFM_ID"
   NS
   # 私有根：先排除存在性；mktemp 建独有目录并写 round 令牌，再用不覆盖改名落位
   KFM_TMP="$(mktemp -d "${KFM_RUN}.tmp.XXXXXX")"
   printf '%s\n' "$KFM_ID" > "$KFM_TMP/round"
   mv -n -T "$KFM_TMP" "$KFM_RUN"
   # 改名跳过时临时目录仍在：说明目标已存在，保留目标并停手
   if [ -e "$KFM_TMP" ]; then
     rm -rf "$KFM_TMP"; echo "目录 $KFM_RUN 已存在：不属于本轮，保留它"; exit 1
   fi
   # 目录由本轮创建成功后写账本；noclobber 保证同名账本不会被截断（出现即保留原值并停止）
   umask 077
   { set -o noclobber; printf 'id=%s\nrun=%s\n' "$KFM_ID" "$KFM_RUN" > "$KFM_REC"; } \
     || { echo "账本 $KFM_REC 已存在：保留原值，停止"; exit 1; }
   cat <<EOF | kubectl --kubeconfig "$KFM_KC" apply -f -
   apiVersion: kos.tsic.top/v1beta1
   kind: Volume
   metadata:
     name: kfm-smoke
     namespace: $KFM_NS
   spec:
     owner: alice
     mobility: node-local
     capacity: 1Gi
   EOF
   kubectl --kubeconfig "$KFM_KC" -n "$KFM_NS" patch volume kfm-smoke --subresource=status --type=merge \
     -p '{"status":{"phase":"Bound"}}'
   echo "本轮已创建：私有根 $KFM_RUN + 账本 $KFM_REC；命名空间 $KFM_NS（smoke-round 标记）"
   ```

   **失败即停：** 任何一步失败都停下，按下面「收尾清理」手动回收。目录或账本已存在时直接停住：空的、非空的都不替换，账本也不覆盖。若在更靠后的步骤失败（建卷、写状态、目录准备），命名空间与私有根可能已经创建：命名空间带本轮标记，账本存在即证明私有根由本轮创建。确认卷已就绪（需要 `volumes` 的 `get`）：运行 `kubectl --kubeconfig "$KFM_KC" -n "$KFM_NS" get volume kfm-smoke -o jsonpath='{.status.phase}'`，输出必须是 `Bound`。若集群里运行着卷调和器把它改回 `Pending`，**停止本轮**并手动清理，不要改用该集群中真实 `Bound` 的卷。确认本轮私有目录存在且为空：

   ```sh
   mkdir -p "$KFM_RUN/volumes/$KFM_NS/kfm-smoke"
   ls -A "$KFM_RUN/volumes/$KFM_NS/kfm-smoke"   # 应无输出
   ```

  **隔离前提与落位方式**：本示例要求运行在**本轮独占、没有其他写入者的可丢弃本机环境**（专用容器/一次性 VM 或一次性主机）。私有根用「存在性检查 + `mktemp` + 不覆盖改名 `mv -n -T`」落位：目标已存在时改名被跳过，脚本发现临时目录仍在就删除临时目录并停止，既有目录原样保留。仍有一个理论窗口：若 `mv -n` 退化为「先检查再改名」，恰在检查与改名之间出现的**同路径空目录**可能被替换。在满足上述独占前提时，该路径只可能由本轮创建，窗口内不发信号、不触及任何其他进程或目录，因此按此前提接受；无法保证独占时，请在专用容器或 VM 中执行本流程。

#### 收尾清理（在终端 A 确认数据面退出后手动执行）

这一段只做三件确定性的事，**不推断任何跨故障状态的归属，也不发信号、不按前缀扫描**：

1. 你先在终端 A 按 `Ctrl-C` 让数据面退出——本段不做任何进程操作。
2. 命名空间：`kos.tsic.top/smoke-round` 标记等于本轮 ID 才删除，否则跳过并提示人工核对。
3. 私有目录：只按本轮已知路径 `$KFM_RUN` 删除，且要求本轮账本 `$KFM_REC` 存在（账本只在本轮创建成功后写入）；没有账本就不删，提示人工核对。

若第 1 步在 `mktemp` 之后、改名之前中断，可能留下 `$KFM_RUN.tmp.XXXXXX`。本段**不按前缀自动删除**：用 `ls -d "$KFM_RUN".tmp.*` 查看，确认是本轮残留后手动删掉那一个路径。

```sh
set +e
KFM_KC=/path/to/disposable-test.kubeconfig   # 与第 1 步相同
KFM_ID=<第 1 步打印的 KFM_ID>
KFM_NS="kfm-smoke-$KFM_ID"
KFM_RUN="/tmp/kfm-smoke-$KFM_ID"
KFM_REC="/tmp/kfm-smoke-$KFM_ID.record"

# 1) 命名空间：只删带本轮标记的（--wait=false 不依赖 watch 权限）
ROUND="$(kubectl --kubeconfig "$KFM_KC" get namespace "$KFM_NS" \
  -o jsonpath='{.metadata.labels.kos\.tsic\.top/smoke-round}' 2>/dev/null)"
if [ "$ROUND" = "$KFM_ID" ]; then
  kubectl --kubeconfig "$KFM_KC" delete namespace "$KFM_NS" --wait=false
else
  echo "命名空间 $KFM_NS 不属于本轮（标记为空或不同），跳过并请人工核对"
fi

# 2) 私有目录：账本 id 与目录 round 令牌都必须存在且等于本轮，才允许删除
LEDGER_ID="$(sed -n 's/^id=//p' "$KFM_REC" 2>/dev/null)"
ROUND_MARK="$(cat "$KFM_RUN/round" 2>/dev/null)"
if [ -f "$KFM_REC" ] && [ "$LEDGER_ID" = "$KFM_ID" ] && [ -d "$KFM_RUN" ] \
   && [ -f "$KFM_RUN/round" ] && [ "$ROUND_MARK" = "$KFM_ID" ]; then
  if rm -rf "$KFM_RUN"; then
    rm -f "$KFM_REC"
  else
    echo "删除 $KFM_RUN 失败：保留账本 $KFM_REC 作为处置记录，人工处理"
  fi
elif [ -d "$KFM_RUN" ]; then
  echo "目录 $KFM_RUN 与账本 $KFM_REC 不能证明同属本轮：保留，人工核对后再处理"
else
  echo "私有根不存在：目录无需删除"
fi

# 3) 目录已不在时才考虑撤账本，且账本 id 必须等于本轮
if [ ! -e "$KFM_RUN" ] && [ -f "$KFM_REC" ]; then
  if [ "$LEDGER_ID" = "$KFM_ID" ]; then
    rm -f "$KFM_REC"
  else
    echo "账本 $KFM_REC 无法确认属于本轮：保留，人工核对"
  fi
fi

# 4) 分开核对：命名空间删除是异步的（Terminating 或 NotFound 都算已提交），本机目录单独看
kubectl --kubeconfig "$KFM_KC" get namespace "$KFM_NS" 2>&1 | tail -1
if [ -e "$KFM_RUN" ]; then echo "目录仍在：$KFM_RUN"; else echo "目录已移除"; fi
```

2. 取得窗口令牌与已批准的校验身份。令牌来自窗口宿主打开的窗口；安装方用 `kosadm window-verification approve <system-component-uid> <package-digest> <app-id> <application-uid>` 批准该后端，并把交付的 Secret（`tls.crt`、`tls.key`、`ca.crt`、`address`）挂载到本轮私有目录，供终端 A 的数据面使用（`KOSD-C-131`）。把明文令牌存在本轮私有目录里，供终端 B 直接读取（它不跨终端）：

   ```sh
   TOKEN="<窗口宿主交付的窗口令牌>"
   printf '%s' "$TOKEN" > "$KFM_RUN/token"          # 明文令牌，终端 B 用它构造鉴权头
   mkdir -p "$KFM_RUN/window-verification"
   # 把 approve 交付的 tls.crt、tls.key、ca.crt、address 放进 $KFM_RUN/window-verification
   ```

3. **终端 A** 启动数据面。把第 1 步打印的 `KFM_ID`、`KFM_RUN`、`KFM_NS` 与同一份测试 kubeconfig 抄进来；可执行文件写在本轮私有目录里，前台运行，退出由你在这里 `Ctrl-C`：

   ```sh
   # 终端 A：以下三个值取自第 1 步打印的输出
   KFM_KC=/path/to/disposable-test.kubeconfig   # 与第 1 步同一份测试 kubeconfig
   KFM_ID=<第 1 步打印的 KFM_ID>
   KFM_RUN=<第 1 步打印的 KFM_RUN>
   KFM_NS=<第 1 步打印的 KFM_NS>
   go build -o "$KFM_RUN/dataplane" ./cmd/kos-filemanager-dataplane
   KOS_FILEMANAGER_ADDR=127.0.0.1:8088 \
   KOS_FILEMANAGER_VOLUME_ROOT="$KFM_RUN/volumes" \
   KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR="$KFM_RUN/window-verification" \
   KOS_FILEMANAGER_ENTRY_ORIGIN="https://filemanager.kos.local" \
   KOS_FILEMANAGER_KUBECONFIG="$KFM_KC" \
   "$KFM_RUN/dataplane"
   ```

   该进程前台运行并占住终端 A，`Ctrl-C` 即退出——不要放到后台（作业控制下 `Ctrl-C` 可能不达进程）。后续检查在**终端 B** 进行。`127.0.0.1:8088` 被别的进程占用时换一个空闲端口，并让第 4–6 步的 URL 用同一个端口。

4. **终端 B** 检查健康：

   ```sh
   # 终端 B
   curl -fsS http://127.0.0.1:8088/healthz
   ```

   应输出 `{"application":"kos-filemanager","observedAt":"..."}`。

5. **终端 B** 上传一个 12 字节的合成文件。从第 2 步持久化的文件读取同一令牌（不重新生成），创建响应直接解析出传输 `ID`：

   ```sh
   # 终端 B
   TOKEN="$(cat "$KFM_RUN/token")"
   BASE="http://127.0.0.1:8088/files/volumes/$KFM_NS/kfm-smoke"
   AUTH="Authorization: Bearer $TOKEN"
   RESP="$(curl -sS -w '\n%{http_code}' -X POST -H "$AUTH" -H 'Content-Type: application/json' \
     -d '{"path":"","name":"hello.txt","size":12}' "$BASE/transfers")"
   printf '%s\n' "$RESP"   # 需看到 201，且 body 含 "state":"open"、"target":"hello.txt"
   ID="$(printf '%s' "$RESP" | head -n -1 | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')"
   test -n "$ID" || echo "未取得传输 ID：跳过写入，按「收尾清理」手动回收"
   ```

   确认上面打印的是 `201` 且 `ID` 非空，再继续。

   ```sh
   printf 'hello, kos!\n' | curl -sS -w '\n%{http_code}' -X PUT --data-binary @- -H "$AUTH" \
     "$BASE/transfers/$ID/content"
   ```

   应答应为 `state":"completed"`、`received":12`、`size":12`。

6. **终端 B** 下载并核对字节与响应头：

   ```sh
   curl -sS -D - -H "$AUTH" "$BASE/download?path=hello.txt" -o "$KFM_RUN/download.bin"
   cat "$KFM_RUN/download.bin"
   ```

   响应头应含 `Content-Length: 12`，正文应为 `hello, kos!` 加一个换行。

7. **收尾：** 先在服务仍可达时删掉本轮写入的文件，业务成功看响应里的 `"deleted":true`（`4xx`/`5xx` 或连不上都会打印提示，不影响清理）；然后在**终端 A 按 Ctrl-C** 停掉数据面，再按「收尾清理」删掉本轮命名空间与私有目录。

   ```sh
   # 终端 B：仅在已经取到 AUTH/BASE 时发删除请求；-f 让 HTTP 拒绝也进入提示分支
   if [ -n "${AUTH:-}" ] && [ -n "${BASE:-}" ]; then
     curl -fsS -X POST -H "$AUTH" -H 'Content-Type: application/json' \
       -d '{"path":"hello.txt","confirm":true}' "$BASE/delete" \
       || echo "删除请求被拒绝或连接失败：继续清理，集群对象与本机目录分别回收"
   else
     echo "尚未取得 AUTH/BASE：跳过文件删除"
   fi
   ```

   然后按「收尾清理」手动执行：先确认终端 A 的数据面已 `Ctrl-C` 退出，再删带本轮标记的命名空间与带本轮账本的私有目录。它分别核对两件事：命名空间的删除已提交（`get` 显示 `Terminating` 或 `NotFound`，删除是异步的）；本机私有目录已移除。删命名空间只回收集群对象，不会删掉本机卷目录，所以两项要分别看；标记或账本不符时它只提示、不删除。

## 文档

- [窗口行为](docs/reference/window.md)：握手、令牌、浏览、预览、传输与变更的窗口侧约定。
- [数据面 API](docs/reference/dataplane-api.md)：路由、鉴权、请求体、状态码与拒绝原因。
- [部署与发行](docs/ops/deploy.md)：打包、装载/卸载、独立数据面与运行输入。
- [测试与验收](docs/verification/tests.md)：构建检查、单元/验收用例与浏览器侧用例。

## 兼容锚

以下旧标题锚仍可解析，各自指向内容现在的落点：

- `#窗口` → [窗口行为](docs/reference/window.md)
- `#数据面` → 本页[用自有测试卷验证上传、下载与清理](#用自有测试卷验证上传下载与清理) 与 [数据面 API](docs/reference/dataplane-api.md)
- `#装载与卸载` → [部署与发行](docs/ops/deploy.md)
- `#构建与测试` → 本页[快速开始](#快速开始) 与 [测试与验收](docs/verification/tests.md)
- `#模块` / `#打包` / `#依赖` → [部署与发行](docs/ops/deploy.md)

<a id="窗口"></a><a id="数据面"></a><a id="装载与卸载"></a><a id="构建与测试"></a><a id="模块"></a><a id="打包"></a><a id="依赖"></a>
