# LAN LLM Bridge

[English](./README_EN.md) | 简体中文

把电脑本地部署的大模型，安全、简单地通过 **局域网 API** 接入手机第三方 AI 客户端（如 Chatbox、NextChat、Cherry Studio、OpenCat、PocketPal）。

## 为什么做这个工具？

- **单个可执行文件，小白友好**：所有网页控制台和手机配置页都打包在单个 `lan-llm-bridge.exe`（约 15 MB）里，双击即自动打开中文控制台。
- **内置 `llama.cpp` 引擎一键管理（方案 A + B）**：
  - **自动下载**：控制台自动检测本机显卡，支持从 `ggml-org/llama.cpp` 官方 Releases 一键下载并校验解压（可选 **Vulkan 通用显卡版 ~40 MB** / **NVIDIA CUDA 版** / **纯 CPU 版**），带实时进度条。
  - **手动兜底**：也可随时打开 `runtime\llama.cpp` 目录手动放入官方引擎。
- **本地模型目录浏览 & 一键启停与高级加速**：
  - 支持系统弹窗选择文件夹或手动添加路径，自动扫描 `.gguf` 与 Ollama 目录，显示文件大小与显存适配建议；
  - 支持高达 `65536` 上下文、**超大 MoE 分级缓存（`--moe-cache-fit`）**、**MTP 多词预测加速（`--spec-type draft-mtp`）**、**KV 缓存量化（`q8_0` / `q4_0` + FlashAttention）**、**单槽位省显存（`-np 1`）**，以及独立 PLE 分片（`--ple`）和自定义参数（如 `--lora`）；
  - 点击卡片上的 **▶ 启动模型** 即可用显卡运行，关闭程序时自动回收显存。
- **手机扫码一键配置 & Coding Agent 友好**：
  - 电脑控制台和终端都会展示 10 分钟有效的配对二维码，手机扫码后一键复制 API 地址、密钥和模型名，自带连通性测试；
  - 完整透传 `/v1/*`（含 `/v1/chat/completions`、`/v1/responses`、`/v1/messages`）、SSE 流式、WebSocket 升级与 Anthropic 请求头（`x-api-key`、`anthropic-version`、`anthropic-beta`），并提供可选的**「强制模型名映射」**开关，避免客户端请求固定模型名时出现 404。
- **默认安全**：
  - API 网关默认只放行局域网私网 IP，并强制校验 API Key（`Bearer` / `x-api-key`）；
  - 管理控制台严格只监听 `127.0.0.1`，手机和同网段设备无法打开；
  - 支持一键开启 **Tailscale（`100.64.0.0/10`）** 虚拟局域网安全远程访问。
- **多后端兼容**：除了直接运行 `.gguf`，也支持一键预设对接 **Ollama**、**LM Studio**、**Strata** 及任何 OpenAI/Anthropic 兼容本地服务。

---

## 架构简图

```text
[手机 / Agent 客户端]  ⇄  [LAN LLM Bridge 网关 :8787]  ⇄  [本地推理后端]
 Chatbox / NextChat        局域网 IP 过滤 + API Key       内置 llama.cpp (:18080)
 Codex / Claude Code       模型名映射 + SSE / WebSocket   或 Strata / Ollama / LM Studio

[电脑浏览器]            ⇄  [LAN LLM Bridge 控制台 :8788]
                           严格仅监听 127.0.0.1
```

---

## 快速开始（4 步）

1. **双击运行 `lan-llm-bridge.exe`**：
   - 首次启动会自动生成 `config.json` 与随机密钥（`sk-lan-...`），并自动打开浏览器控制台 `http://127.0.0.1:8788`。
   - **提示**：手机聊天期间请保持命令行黑窗口开启（最小化即可，不要点 × 关闭）。
2. **获取推理引擎**（二选一）：
   - 如果你直接跑 `.gguf` 模型且还没装引擎：在控制台点击 **“一键下载官方引擎”**（N 卡/A 卡/核显推荐 Vulkan 版约 40 MB；RTX 显卡也可选 CUDA 版），等进度条完成即可；
   - 如果你电脑已经在跑 **Ollama** 或 **LM Studio**：直接在右侧“本地模型服务设置”点对应预设保存即可。
3. **选择模型并启动**：
   - 点击 **“浏览文件夹”** 选择你存放 `.gguf` 模型的目录（例如 `D:\models`），或直接填路径添加。
   - 在模型卡片上选好上下文长度（8GB 显存推荐 `8192`，Qwen3 日常聊天建议勾选“关闭深度思考”），点击 **▶ 启动模型**。
4. **手机扫码开聊**：
   - 确认手机与电脑在**同一个局域网网段**（例如同连一个路由器 Wi-Fi）。
   - 用手机扫码打开配置页，点“测试连接”确认通畅，再一键复制 API 地址、API 密钥和模型名，填进手机 AI 客户端的 **OpenAI API 兼容** 设置即可。

---

## 常见问题排查

1. **手机提示 `failed to connect` / 无法连接**
   - 确认电脑上的 `lan-llm-bridge.exe` 黑色窗口仍在运行。
   - 查看手机 Wi-Fi 详情里的 IP 地址，确认与电脑控制台选中的局域网 IP 前三段一致（比如都是 `192.168.8.xxx`）。若电脑插网线而手机连的是另一台路由器 Wi-Fi，请让电脑连同一 Wi-Fi 或开启 Windows 移动热点。
   - 若手机开启了代理/VPN，请将 `192.168.0.0/16` 加入直连/绕过局域网。
   - Windows 防火墙首次弹窗请勾选 **专用网络** 并允许；或在管理员 PowerShell 放行端口（默认 `8787`）：
     ```powershell
     netsh advfirewall firewall add rule name="LAN LLM Bridge" dir=in action=allow protocol=TCP localport=8787 profile=private
     ```
2. **部分手机客户端提示 404**
   - 有的客户端会自动在 Base URL 后拼接 `/v1`。若填 `http://192.168.x.x:8787/v1` 报 404，尝试去掉末尾 `/v1` 仅填 `http://192.168.x.x:8787`。
3. **出门在外想用 5G 连回家里的电脑**
   - 不建议把未加密端口直接暴露到公网。推荐在电脑和手机上安装免费的 **Tailscale**，在控制台勾选 **“允许 Tailscale 虚拟局域网（100.64.0.0/10）”** 后选 `100.x.x.x` 扫码即可。

---

## 从源码编译

需要 Go 1.22 或更高版本：

```powershell
go test -v ./...
go build -o lan-llm-bridge.exe .
```

命令行可选参数：

```text
lan-llm-bridge.exe --config config.json --gateway-port 8787 --admin-port 8788 --no-browser
```

---

## 致谢、协议与免责声明

- **许可协议（禁止商用）**：本项目源码与发布包采用 **[PolyForm Noncommercial License 1.0.0](./LICENSE)** 协议发布。
  - ✅ 允许**免费用于个人学习、研究、测试及非商业用途**，允许在保留原版权与本协议声明的前提下进行非商业修改与分发。
  - ❌ **严禁任何形式的商业用途**：未经作者书面授权，禁止将本项目（含修改/衍生版本）用于商业运营、付费托管、打包售卖、集成到商业产品中或提供收费服务。
- 第三方开源依赖（`github.com/skip2/go-qrcode`、Go 标准库）及外部可选组件（`llama.cpp`、NVIDIA CUDA 运行库、Ollama、LM Studio 等）的完整版权与协议说明请见 **[THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)**。
- **不随仓分发声明**：本仓库及发布包仅包含网关与控制台程序，**不包含** `llama.cpp` 二进制文件、NVIDIA CUDA 专有运行库或任何模型权重文件。
- **安全与免责声明**：本软件按“现状”提供，仅作为本地局域网 API 网关与进程管理工具，不提供任何模型权重，也不对模型输出内容负责；请遵守所在地区法律法规及所加载模型的许可协议，切勿将未加密 HTTP 端口直接暴露到公网。
- **商标声明**：文档中提及的 OpenAI、Ollama、LM Studio、llama.cpp、NVIDIA、CUDA、Vulkan、Tailscale、Qwen 等商标均归各自权利人所有，本项目与上述机构无隶属关系。
