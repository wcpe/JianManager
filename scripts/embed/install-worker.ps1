# JianManager Worker Node 安装脚本（Windows PowerShell）。
#  脚本退化为「取二进制 + 调 worker setup」，不再自己拼装安装编排。
#
# 两阶段（参考 GitHub Actions Runner「下载」与「config+run」分离）：
#   [下载阶段] 取 Worker 二进制。安装目录（或 -Binary 指向处）已有完整二进制则跳过下载。
#   [上线阶段] 调 `worker --control-plane ... --token ...`，由 Worker 自己写 worker.yml +
#  携 enrollment token 首注册 + 持久化身份 + 转入 run（worker 免配置自启 setup）。
#              本脚本不再自己写 worker.yml（配置归属回到 Worker 自身）。
#   可选 -Service 注册 Windows 服务常驻：服务可执行直接跑 worker（首次 setup 写配置 + 持久化身份后，
#   服务重启复用持久化配置，不再依赖 token）。
#
# 阶段控制：
#   -DownloadOnly   只下载/准备二进制，不上线（下载与上线分两次执行时用）
#   -SkipDownload   跳过下载，直接用安装目录已有二进制上线
#   缺省            顺序两段：下载（按需）→ 上线
#
# 一键命令形态（面板「添加节点」生成、直接粘贴到 PowerShell）：
#   iex (iwr <cp>/install-worker.ps1 -UseBasicParsing).Content; Install-JianManagerWorker -ControlPlane <cp-grpc> -Token <jmet_...> [-Name N] [-Service]
#   注意：必须 `iex (iwr ...).Content`（喂内容字符串）。`iwr ... | iex` 会把响应对象管道给 iex，
#   其串化损坏 UTF-8（CJK）正文，PowerShell 7.x 解析报「Variable reference is not valid ':'」（FIX-1）。
#
# enrollment token 一次性、限时；仅经参数/环境变量传入，绝不写入磁盘（worker setup 同样不落盘）。
# 注册成功后 CP 换发的 node_uuid/node_secret 由 Worker 持久化到 <DataDir>\etc\node-identity.json。

function Install-JianManagerWorker {
    [CmdletBinding()]
    param(
        # Control Plane gRPC 地址 host:port（上线阶段必填）。
        [string]$ControlPlane = "",
        # 一次性 enrollment token 明文（上线阶段必填，面板「添加节点」生成）。
        [string]$Token = "",
        # 节点名（可选，留空由 Worker/CP 预设名生效）。
        [string]$Name = "",
        # 本地已拷贝的 Worker 二进制路径（离线/内网兜底，跳过下载）。
        [string]$Binary = "",
        # Worker 二进制下载基址/地址（可选）。也可用环境变量 JIANMANAGER_WORKER_DOWNLOAD_URL 指向镜像。
        # 面板一键命令默认传入 CP-local 地址；脚本直接运行时回退 GitHub Releases latest
        # （产物命名契约：worker-<os>-<arch>.exe）。
        [string]$DownloadUrl = $(if ($env:JIANMANAGER_WORKER_DOWNLOAD_URL) { $env:JIANMANAGER_WORKER_DOWNLOAD_URL } else { "https://github.com/wcpe/JianManager/releases/latest/download" }),
        # 安装目录（默认 C:\JianManager）。
        [string]$InstallDir = "C:\JianManager",
        # 数据根目录（默认 <InstallDir>\data）。
        [string]$DataDir = "",
        # Worker WS 终端端口（默认 9102）。
        [int]$WsPort = 9102,
        # 仅信任本机预置的 CA 或系统根，不通过安装脚本下载信任锚。
        [switch]$GrpcTls,
        [ValidateNotNullOrEmpty()][string]$GrpcTlsCAFile,
        [ValidateNotNullOrEmpty()][string]$GrpcTlsServerName,
        # 注册 Windows 服务（开机自启、常驻自连）。
        [switch]$Service,
        # 只下载/准备二进制，不上线。
        [switch]$DownloadOnly,
        # 跳过下载，直接用安装目录已有二进制上线。
        [switch]$SkipDownload,
        # 不安装 jmctl 紧急控制台 CLI（默认随 Worker 一并装到 <InstallDir>\bin\jmctl.exe）。
        [switch]$NoJmctl
    )

    $ErrorActionPreference = "Stop"
    if (-not $DataDir) { $DataDir = Join-Path $InstallDir "data" }

    # 前台与 Windows 服务共用一套入参。未显式设置时让已有的 worker.yml 继续生效。
    $tlsEnv = @{
        JIANMANAGER_GRPC_TLS_ENABLED = $env:JIANMANAGER_GRPC_TLS_ENABLED
        JIANMANAGER_GRPC_TLS_CA_FILE = $env:JIANMANAGER_GRPC_TLS_CA_FILE
        JIANMANAGER_GRPC_TLS_SERVER_NAME = $env:JIANMANAGER_GRPC_TLS_SERVER_NAME
    }
    if ($GrpcTls) { $tlsEnv.JIANMANAGER_GRPC_TLS_ENABLED = 'true' }
    if ($GrpcTlsCAFile -or $GrpcTlsServerName) {
        if ($tlsEnv.JIANMANAGER_GRPC_TLS_ENABLED -notin @('1', 't', 'true')) {
            throw "指定 CA 或服务名需要同时开启 -GrpcTls"
        }
        if ($GrpcTlsCAFile) { $tlsEnv.JIANMANAGER_GRPC_TLS_CA_FILE = $GrpcTlsCAFile }
        if ($GrpcTlsServerName) { $tlsEnv.JIANMANAGER_GRPC_TLS_SERVER_NAME = $GrpcTlsServerName }
    }

    if ($DownloadOnly -and $SkipDownload) {
        throw "-DownloadOnly 与 -SkipDownload 互斥"
    }
    # 上线阶段才校验 CP/token（仅下载时无需）。
    if (-not $DownloadOnly) {
        if (-not $ControlPlane) { throw "缺少 -ControlPlane（上线阶段必填）" }
        if (-not $Token) { throw "缺少 -Token（enrollment token，上线阶段必填）" }
    }

    # 探测架构（Worker 仅 amd64/arm64）。
    $arch = switch ($env:PROCESSOR_ARCHITECTURE) {
        "AMD64" { "amd64" }
        "ARM64" { "arm64" }
        default { throw "不支持的架构 $($env:PROCESSOR_ARCHITECTURE)（请用 -Binary 指定二进制）" }
    }
    Write-Host "[1/4] 平台: windows/$arch，安装目录: $InstallDir，数据根: $DataDir"

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
    $binPath = Join-Path $InstallDir "jianmanager-worker.exe"

    # Test-CompleteBinary 判定路径是否为「完整」Worker 二进制：存在 + 非空。
    # 命中即视为已就绪、可跳过下载（安装目录/工作目录已有文件时绝不联网）。
    function Test-CompleteBinary([string]$p) {
        return (Test-Path -LiteralPath $p -PathType Leaf) -and ((Get-Item -LiteralPath $p).Length -gt 0)
    }

    # Find-LocalWorkerCandidate：安装目录与当前工作目录下的常见文件名（slim/离线场景）。
    function Find-LocalWorkerCandidate {
        $candidates = @(
            $binPath,
            (Join-Path $InstallDir "worker-windows-$arch.exe"),
            (Join-Path $InstallDir "jianmanager-worker.exe"),
            (Join-Path (Get-Location) "worker-windows-$arch.exe"),
            (Join-Path (Get-Location) "jianmanager-worker.exe"),
            (Join-Path (Get-Location) "worker.exe")
        )
        foreach ($c in $candidates) {
            if (Test-CompleteBinary $c) { return $c }
        }
        return $null
    }

    # 下载阶段优先级：-SkipDownload → -Binary → 本机已有 → 镜像/DownloadUrl。
    Write-Host "[2/4] 准备 Worker 二进制"
    if ($SkipDownload) {
        if (Test-CompleteBinary $binPath) {
            Write-Host "      -SkipDownload：已存在完整二进制，跳过下载 ($binPath)"
        } else {
            throw "-SkipDownload 但安装目录无完整二进制: $binPath（请先 -DownloadOnly 下载，或用 -Binary 指向已有二进制，或把 worker 放到安装目录）"
        }
    } elseif ($Binary) {
        # 显式 -Binary：若它本身就是目标路径且已完整，免拷贝。
        if (-not (Test-Path -LiteralPath $Binary)) { throw "-Binary 指定的文件不存在: $Binary" }
        # 规范化全路径比较（GetFullPath 不要求路径存在，避免对未生成的 $binPath 解析报错）。
        $binaryFull = [System.IO.Path]::GetFullPath($Binary)
        $binPathFull = [System.IO.Path]::GetFullPath($binPath)
        if (($binaryFull -eq $binPathFull) -and (Test-CompleteBinary $binPath)) {
            Write-Host "      -Binary 即安装路径且已完整，跳过拷贝 ($binPath)"
        } else {
            Write-Host "      拷贝本地二进制: $Binary -> $binPath"
            Copy-Item -Force -Path $Binary -Destination $binPath
        }
    } elseif (Test-CompleteBinary $binPath) {
        Write-Host "      安装目录已有完整二进制，跳过下载 ($binPath)"
    } elseif ($localSrc = Find-LocalWorkerCandidate) {
        if ($localSrc -eq $binPath) {
            Write-Host "      已存在完整二进制，跳过下载 ($binPath)"
        } else {
            Write-Host "      使用本机已有 Worker（不下载）: $localSrc -> $binPath"
            Copy-Item -Force -Path $localSrc -Destination $binPath
        }
    } elseif ($DownloadUrl) {
        $url = $DownloadUrl
        $url = $url.Replace("{os}", "windows").Replace("{arch}", $arch)
        # 产物命名契约: <base>/worker-windows-<arch>.exe；若已指向具体产物文件或 CP-local worker-assets 端点则原样用。
        if (($url -notlike "*worker-*") -and ($url -notlike "*/worker-assets/*/worker*")) {
            $url = $url.TrimEnd("/") + "/worker-windows-$arch.exe"
        }
        Write-Host "      本机无 Worker，从镜像/源下载: $url"
        Invoke-WebRequest -Uri $url -OutFile $binPath -UseBasicParsing
    } else {
        throw "本机无 Worker，且未提供 -DownloadUrl / JIANMANAGER_WORKER_DOWNLOAD_URL（可将 worker-windows-$arch.exe 放到安装目录或当前目录，或用 -Binary / 镜像基址）"
    }

    # ---- jmctl 注入（需求 1.1）----
    # 随 Worker 把 jmctl 紧急控制台放到 <InstallDir>\bin\jmctl.exe，供 CP 失联时本机救援。
    # 来源为 CP 内嵌路由 /downloads/jmctl-windows-amd64.exe（匿名可读，不依赖 GitHub）。
    # 非阻断：任一步失败只告警，不影响 Worker 安装；已存在且 sha256 相同则跳过。
    if (-not $NoJmctl) {
        try {
            # CP HTTP 基址：仅从 CP-local 下载源推导（GitHub Releases 上没有 jmctl）。
            $cpOrigin = $null
            if ($DownloadUrl -match '^(https?://[^/]+)') { $cpOrigin = $Matches[1] }
            if (-not $cpOrigin) {
                Write-Host "      (jmctl：下载源非 CP，跳过)"
            } else {
                $binDir = Join-Path $InstallDir "bin"
                New-Item -ItemType Directory -Force -Path $binDir | Out-Null
                $jmctlPath = Join-Path $binDir "jmctl.exe"
                $wantSha = ""
                try {
                    $manifest = Invoke-RestMethod -Uri "$cpOrigin/downloads/jmctl-manifest.json" -TimeoutSec 15
                    $asset = $manifest.assets | Where-Object { $_.file -eq 'jmctl-windows-amd64.exe' } | Select-Object -First 1
                    if ($asset) { $wantSha = $asset.sha256 }
                } catch { Write-Host "      (jmctl：清单不可达，尝试直接下载)" }
                if ($wantSha -and (Test-Path $jmctlPath)) {
                    $haveSha = (Get-FileHash -Algorithm SHA256 $jmctlPath).Hash.ToLower()
                    if ($haveSha -eq $wantSha) {
                        Write-Host "      jmctl 已存在且为同版本，跳过 ($jmctlPath)"
                        $wantSha = "__same__"
                    }
                }
                if ($wantSha -ne "__same__") {
                    $tmp = Join-Path $binDir ".jmctl.$([guid]::NewGuid().ToString('N')).tmp"
                    $url = "$cpOrigin/downloads/jmctl-windows-amd64.exe"
                    try {
                        Invoke-WebRequest -Uri $url -OutFile $tmp -UseBasicParsing -TimeoutSec 60
                        if ($wantSha) {
                            $gotSha = (Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLower()
                            if ($gotSha -ne $wantSha) { throw "sha256 校验不符" }
                        }
                        Move-Item -Force $tmp $jmctlPath
                        Write-Host "      jmctl 已安装到 $jmctlPath"
                    } catch {
                        Remove-Item -Force $tmp -ErrorAction SilentlyContinue
                        Write-Host "      (jmctl：下载/校验失败，不影响 Worker 安装: $_)"
                    }
                }
            }
        } catch {
            Write-Host "      (jmctl：注入失败，不影响 Worker 安装: $_)"
        }
    }

    if ($DownloadOnly) {
        Write-Host "[3/4] -DownloadOnly：二进制已就绪，跳过上线 ($binPath)"
        Write-Host "[4/4] 完成。上线请再跑: & '$binPath' --control-plane <cp:9100> --token <jmet_...> [--name N]"
        Write-Host "      或经本脚本: Install-JianManagerWorker -SkipDownload -ControlPlane <cp> -Token <jmet_...>"
        return
    }

    # 上线阶段：调 worker setup（传参/env），由 Worker 自配 + 注册 + run。
    #  Worker 免配置自启 setup：非 TTY 下从 --control-plane/--token/--name/--ws-port/
    # --data-dir + JIANMANAGER_* env 读，自己写 worker.yml + 注册 + 持久化身份 + 转 run。
    # 脚本据此把入参喂给 worker，不再自己写 worker.yml。token 仅经 env 传、绝不落盘。
    if ($Service) {
        # 注册 Windows 服务：服务 ImagePath 直接跑 worker（无配置 → 首次自启 setup）。CP/节点名/端口
        # 经服务进程级环境注入（HKLM 服务 Environment 多字符串值），首次 setup 据此写配置 + 注册 +
        # 持久化身份后，后续重启 worker 判「已配置」直接 run、不再用 token。token 一次性、仅注入服务环境。
        Write-Host "[3/4] 注册 Windows 服务 JianManagerWorker（ImagePath 跑 worker 自配 setup）"
        $svcName = "JianManagerWorker"
        # ImagePath 仅指向 worker.exe 本体（不带配置文件参数；worker 自配 setup 从环境读入参）。
        $binArgs = "`"$binPath`""
        if (Get-Service -Name $svcName -ErrorAction SilentlyContinue) {
            Stop-Service -Name $svcName -Force -ErrorAction SilentlyContinue
            sc.exe delete $svcName | Out-Null
            Start-Sleep -Seconds 1
        }
        New-Service -Name $svcName -BinaryPathName $binArgs -DisplayName "JianManager Worker Node" -StartupType Automatic | Out-Null
        # 服务进程环境注入上线入参（首次自配 setup 用；token 一次性）。
        $envEntries = @(
            "JIANMANAGER_CONTROL_PLANE_GRPC=$ControlPlane",
            "JIANMANAGER_ENROLL_TOKEN=$Token",
            "JIANMANAGER_WS_PORT=$WsPort",
            "JIANMANAGER_DATA_DIR=$DataDir"
        )
        if ($Name) { $envEntries += "JIANMANAGER_NODE_NAME=$Name" }
        foreach ($key in $tlsEnv.Keys) {
            if ($tlsEnv[$key]) { $envEntries += "$key=$($tlsEnv[$key])" }
        }
        $svcKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$svcName"
        Set-ItemProperty -Path $svcKey -Name "Environment" -Value $envEntries -Type MultiString
        Start-Service -Name $svcName
        Write-Host "[4/4] 完成。服务已启动（首次自配上线），查看状态: Get-Service $svcName"
    } else {
        Write-Host "[3/4] 未指定 -Service，前台调 worker 自配上线（Ctrl+C 退出；生产建议加 -Service）"
        Write-Host "[4/4] 启动 Worker（首次自配 setup）..."
        # 前台上线：CP/节点名/WS 端口经参数传，token 仅经 env（不出现在进程命令行参数里）。
        $wargs = @("--control-plane", $ControlPlane, "--ws-port", "$WsPort", "--data-dir", $DataDir)
        if ($Name) { $wargs += @("--name", $Name) }
        $previousEnv = @{}
        Push-Location $InstallDir
        try {
            foreach ($key in $tlsEnv.Keys) {
                if ($tlsEnv[$key]) {
                    $previousEnv[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
                    [Environment]::SetEnvironmentVariable($key, $tlsEnv[$key], 'Process')
                }
            }
            $env:JIANMANAGER_ENROLL_TOKEN = $Token
            & $binPath @wargs
        } finally {
            foreach ($key in $previousEnv.Keys) {
                [Environment]::SetEnvironmentVariable($key, $previousEnv[$key], 'Process')
            }
            Pop-Location
            Remove-Item Env:JIANMANAGER_ENROLL_TOKEN -ErrorAction SilentlyContinue
        }
    }
}

# 若脚本被直接执行（非经 iex 引入后调函数），且带了参数，则透传给函数。
if ($MyInvocation.InvocationName -ne '.' -and $args.Count -gt 0) {
    Install-JianManagerWorker @args
}
