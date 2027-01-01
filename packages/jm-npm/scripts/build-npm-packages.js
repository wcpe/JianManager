#!/usr/bin/env node
"use strict"

// 仅消费 Release 已验证的轻量制品。两个 registry 都先完成整批打包与冲突检查，
// 再发布全部平台分包，最后才发布依赖它们的主包。
const { execFileSync } = require("node:child_process")
const { createHash } = require("node:crypto")
const fs = require("node:fs")
const os = require("node:os")
const path = require("node:path")
const { setTimeout: pause } = require("node:timers/promises")

const root = path.resolve(__dirname, "..")
const repo = path.resolve(root, "../..")
const repository = { type: "git", url: "git+https://github.com/wcpe/JianManager.git" }
const registries = { npmjs: "https://registry.npmjs.org/", github: "https://npm.pkg.github.com/" }
const tools = {
  jm: { template: "package.json", platforms: ["linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64", "win32-x64"] },
  jmctl: { template: "jmctl.json", platforms: ["linux-x64", "win32-x64"] },
}

function parseArgs(args) {
  const options = { publish: false, dryRun: false, registry: "npmjs" }
  while (args.length) {
    const arg = args.shift()
    if (arg === "--publish") options.publish = true
    else if (arg === "--dry-run") options.dryRun = true
    else if (arg === "--registry" && Object.hasOwn(registries, args[0])) options.registry = args.shift()
    else throw Error("参数无效，仅允许 --publish、--dry-run 或 --registry npmjs|github")
  }
  return options
}

function resolveVersion() {
  return (process.env.JM_VERSION || "").trim() || execFileSync(
    process.execPath, [path.join(repo, "scripts", "release-metadata.mjs"), "--print-version"],
    { cwd: repo, encoding: "utf8" },
  ).trim()
}

function prepareDir(dir, manifest) {
  fs.rmSync(dir, { recursive: true, force: true })
  fs.mkdirSync(path.join(dir, "bin"), { recursive: true })
  fs.writeFileSync(path.join(dir, "package.json"), JSON.stringify(manifest, null, 2) + "\n")
  return { dir, manifest }
}

function copyExecutable(from, to) {
  const info = fs.lstatSync(from)
  if (!info.isFile() || !info.size) throw Error("无效的制品：" + path.basename(from))
  fs.copyFileSync(from, to)
  // Actions 的下载步骤可能把文件权限统一改成 0644。
  fs.chmodSync(to, 0o755)
}

function buildPackages({ dist, output, version }) {
  if (!/^\d+\.\d+\.\d+(?:-dev(?:\+g[0-9a-f]+)?)?$/.test(version)) throw Error("版本号无效")
  const native = []
  const mains = []
  for (const [tool, { template, platforms }] of Object.entries(tools)) {
    const main = JSON.parse(fs.readFileSync(path.join(root, template), "utf8"))
    const name = "@wcpe/" + tool
    const names = platforms.map(id => name + "-" + id)
    if (main.name !== name || main.repository.url !== repository.url ||
        main.bin[tool] !== "bin/" + tool + ".js" ||
        Object.keys(main.optionalDependencies).length !== names.length ||
        !names.every(n => main.optionalDependencies[n] === main.version)) {
      throw Error(name + " 入口、来源或平台清单与对应模板不一致")
    }
    for (const id of platforms) {
      const [platform, arch] = id.split("-")
      const ext = platform === "win32" ? ".exe" : ""
      const file = tool + "-" + id.replace("win32", "windows").replace("x64", "amd64") + ext
      const dir = path.join(output, tool + "-" + id)
      const manifest = {
        name: name + "-" + id, version, repository, os: [platform], cpu: [arch],
        description: tool + " 的 " + id + " 制品，请安装 " + name,
        engines: main.engines, files: ["bin"],
      }
      native.push(prepareDir(dir, manifest))
      copyExecutable(path.join(dist, file), path.join(dir, "bin", tool + ext))
      fs.writeFileSync(path.join(dir, "README.md"),
        "# " + manifest.name + "\n\n由 npm 按平台自动选择。请安装主包 " + name + "。\n")
    }
    const dir = path.join(output, tool + "-main")
    mains.push(prepareDir(dir, {
      ...main, version, optionalDependencies: Object.fromEntries(names.map(n => [n, version])),
    }))
    copyExecutable(path.join(root, "bin", "jm.js"), path.join(dir, main.bin[tool]))
    fs.copyFileSync(path.join(root, "README.md"), path.join(dir, "README.md"))
  }
  return [...native, ...mains]
}

// Windows 下直接调用 Node 附带的 npm-cli，避免 shell 二次解析路径或参数。
function npm(args, cwd, env) {
  const windows = process.platform === "win32"
  const argv = windows
    ? [path.join(path.dirname(process.execPath), "node_modules/npm/bin/npm-cli.js"), ...args]
    : args
  return execFileSync(windows ? process.execPath : "npm", argv,
    { cwd, env, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] })
}

function packPackages(packages, output, env) {
  const tarDir = path.join(output, "packs")
  fs.mkdirSync(tarDir, { recursive: true })
  const offline = Object.fromEntries(Object.entries(env).filter(([key]) =>
    !/^(?:ACTIONS_ID_TOKEN_|NPM_(CONFIG_|ID_TOKEN$|TOKEN$)|GH_TOKEN$|GITHUB_TOKEN$|NODE_AUTH_TOKEN$)/i.test(key)))
  return packages.map(({ dir, manifest }) => {
    const [info] = JSON.parse(npm(["pack", "--offline", "--json", "--ignore-scripts", "--pack-destination", tarDir], dir, offline))
    const bin = fs.readdirSync(path.join(dir, "bin"))
    const entry = info.files.find(f => f.path === "bin/" + bin[0])
    if (info.name !== manifest.name || info.version !== manifest.version || !info.integrity ||
        bin.length !== 1 || !entry || !entry.size || (process.platform !== "win32" && !(entry.mode & 0o111))) {
      throw Error("归档校验失败：" + manifest.name)
    }
    const file = path.join(tarDir, info.filename)
    return { name: info.name, version: info.version, integrity: info.integrity, size: info.size, file }
  })
}

// 分离用户 npmrc、作用域 registry 和工作流认证。只有 npmjs 作业保留 OIDC 请求能力。
function publishEnv(registry, version, input) {
  if (!Object.hasOwn(registries, registry) || !/^\d+\.\d+\.\d+$/.test(version) ||
      input.GITHUB_ACTIONS !== "true" || input.GITHUB_REPOSITORY !== "wcpe/JianManager" ||
      input.GITHUB_REF !== "refs/tags/v" + version) {
    throw Error("仅允许从 wcpe/JianManager 的正式版本标签发布")
  }
  const env = Object.fromEntries(Object.entries(input).filter(([key]) =>
    !/^(?:npm_config_|npm_token$|npm_id_token$|gh_token$|github_token$|node_auth_token$)/i.test(key)))
  if (registry === "github") {
    delete env.ACTIONS_ID_TOKEN_REQUEST_URL
    delete env.ACTIONS_ID_TOKEN_REQUEST_TOKEN
    const { NODE_AUTH_TOKEN } = input
    if (!NODE_AUTH_TOKEN) throw Error("缺少 GitHub Packages 发布授权")
    return { ...env, NODE_AUTH_TOKEN }
  }
  if (!env.ACTIONS_ID_TOKEN_REQUEST_URL || !env.ACTIONS_ID_TOKEN_REQUEST_TOKEN) {
    throw Error("npm 可信发布缺少 GitHub OIDC 授权")
  }
  return env
}

async function publishedIntegrity(pkg, registry, env, request = fetch) {
  const endpoint = registries[registry] + pkg.name.replace("/", "%2f")
  const headers = registry === "github" ? { authorization: "Bearer " + env.NODE_AUTH_TOKEN } : {}
  const res = await request(endpoint, { headers, redirect: "error", signal: AbortSignal.timeout(30000) })
  if (res.status === 404) return null
  if (!res.ok) throw Error(pkg.name + " 无法核验已发布版本，HTTP " + res.status)
  const { versions } = await res.json()
  if (!versions || Array.isArray(versions) || typeof versions !== "object") throw Error(pkg.name + " 未收到版本清单")
  const item = versions[pkg.version]
  if (!item) {
    // 禁止在重跑旧工作流时把 latest 指回早期版本，且须在第一次写入前发现。
    const current = pkg.version.split(".").map(Number)
    for (const key of Object.keys(versions)) {
      if (!/^\d+\.\d+\.\d+$/.test(key)) continue
      const parts = key.split(".").map(Number)
      const diff = parts.findIndex((n, i) => n !== current[i])
      if (diff >= 0 && parts[diff] > current[diff]) throw Error(pkg.name + " 已有更高版本，请人工核对旧标签")
    }
    return null
  }
  // GitHub Packages 的旧元数据可能缺 SRI。只能从同一注册表取原件，且不给重定向站点授权。
  if (registry === "github" && !item.dist?.integrity && item.dist?.tarball) {
    const url = new URL(item.dist.tarball)
    if (url.origin !== new URL(registries.github).origin) throw Error("GitHub 归档来源不符")
    const archive = await request(url.href, { headers, redirect: "error", signal: AbortSignal.timeout(60000) })
    if (!archive.ok) throw Error(pkg.name + " 无法读取 GitHub 归档")
    const hash = createHash("sha512")
    let bytes = 0
    for await (const chunk of archive.body) {
      bytes += chunk.length
      if (bytes > pkg.size) throw Error(pkg.name + " 已发布归档长度冲突")
      hash.update(chunk)
    }
    if (bytes !== pkg.size) throw Error(pkg.name + " 已发布归档长度冲突")
    return "sha512-" + hash.digest("base64")
  }
  if (!item.dist?.integrity) throw Error(pkg.name + " 缺少已发布归档摘要，拒绝覆盖")
  return item.dist.integrity
}

function publishArgs(pkg, registry) {
  const args = ["publish", pkg.file, "--ignore-scripts", "--registry", registries[registry]]
  if (registry === "npmjs") args.push("--access", "public", "--provenance")
  return args
}

async function publishAll(packs, lookup, publish, wait = pause) {
  const pending = []
  for (const pkg of packs) {
    const existing = await lookup(pkg)
    if (existing === null) pending.push(pkg)
    else if (existing !== pkg.integrity) throw Error(pkg.name + " 同版本内容冲突，停止发布")
    else console.log("跳过相同归档", pkg.name, pkg.version)
  }
  for (const pkg of pending) {
    await publish(pkg)
    // 注册表的元数据可能晚于发布应答。只重查，不重复写入同一版本。
    let digest = await lookup(pkg)
    for (const delay of [1000, 2000, 4000, 8000, 16000]) {
      if (digest !== null) break
      await wait(delay)
      digest = await lookup(pkg)
    }
    if (digest !== pkg.integrity) throw Error(pkg.name + " 发布后摘要无法核实，停止后续发布")
  }
}

async function main() {
  const options = parseArgs(process.argv.slice(2))
  const version = resolveVersion()
  const output = path.join(repo, ".tmp/jm-npm-build")
  const packages = buildPackages({ version, dist: path.join(repo, "dist"), output })
  console.log("已生成", packages.length, "个包，版本", version)
  if (!options.publish && !options.dryRun) return
  const packs = packPackages(packages, output, process.env)
  for (const pkg of packs) console.log(pkg.name, pkg.version, pkg.integrity)
  if (options.dryRun) {
    console.log("本地归档已验证，未连接发布仓库")
    return
  }
  const { registry } = options
  const env = publishEnv(registry, version, process.env)
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), "jm-registry-"))
  try {
    env.NPM_CONFIG_USERCONFIG = path.join(temp, "user.npmrc")
    env.NPM_CONFIG_GLOBALCONFIG = path.join(temp, "global.npmrc")
    fs.writeFileSync(env.NPM_CONFIG_GLOBALCONFIG, "")
    const url = registries[registry]
    const config = ["@wcpe:registry=" + url]
    if (registry === "github") {
      // npm 在运行时展开环境变量，临时文件中只存占位符。
      const scope = "//" + new URL(url).host + "/:_authToken"
      config.push(scope + "=${NODE_AUTH_TOKEN}")
    }
    fs.writeFileSync(env.NPM_CONFIG_USERCONFIG, config.join("\n") + "\n", { mode: 0o600 })
    await publishAll(packs, pkg => publishedIntegrity(pkg, registry, env), async pkg => {
      console.log("发布", registry, pkg.name, pkg.version)
      npm(publishArgs(pkg, registry), temp, env)
    })
  } finally {
    fs.rmSync(temp, { recursive: true, force: true })
  }
}

module.exports = { buildPackages, packPackages, publishAll, publishEnv, publishedIntegrity, publishArgs, parseArgs, npm }
if (require.main === module) {
  main().catch(err => {
    console.error("npm 制品处理失败：", err.message)
    process.exitCode = 1
  })
}
