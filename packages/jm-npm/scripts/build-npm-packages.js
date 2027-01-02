#!/usr/bin/env node
"use strict"

// 仅消费 Release 已验证的轻量制品。两个 registry 都先完成整批打包与冲突检查，
// 再发布全部平台分包，最后才发布依赖它们的主包。
const { execFileSync } = require("node:child_process")
const { createHash } = require("node:crypto")
const { isDeepStrictEqual } = require("node:util")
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
  const options = { publish: false, dryRun: false, registry: "npmjs", packsDir: "" }
  while (args.length) {
    const arg = args.shift()
    if (arg === "--publish") options.publish = true
    else if (arg === "--dry-run") options.dryRun = true
    else if (arg === "--registry" && Object.hasOwn(registries, args[0])) options.registry = args.shift()
    else if (arg === "--packs-dir" && args[0]) options.packsDir = path.resolve(args.shift())
    else throw Error("参数无效，仅允许 --publish、--dry-run、--packs-dir 或 --registry npmjs|github")
  }
  return options
}

function architectureMatches(data, platform, arch) {
  if (platform === "linux" && data.length >= 20 && data.subarray(0, 4).equals(Buffer.from([0x7f, 0x45, 0x4c, 0x46]))) {
    const machine = data.readUInt16LE(18)
    return data[4] === 2 && data[5] === 1 &&
      ((arch === "x64" && machine === 62) || (arch === "arm64" && machine === 183))
  }
  if (platform === "win32" && data.length >= 0x40 && data[0] === 0x4d && data[1] === 0x5a) {
    const pe = data.readUInt32LE(0x3c)
    return pe + 6 <= data.length && data.subarray(pe, pe + 4).equals(Buffer.from("PE\0\0")) &&
      arch === "x64" && data.readUInt16LE(pe + 4) === 0x8664
  }
  if (platform === "darwin" && data.length >= 8 && data.readUInt32LE(0) === 0xfeedfacf) {
    const cpu = data.readUInt32LE(4)
    return (arch === "x64" && cpu === 0x01000007) || (arch === "arm64" && cpu === 0x0100000c)
  }
  return false
}

function validateExecutable(file, tool, id, version) {
  validateProgram(fs.readFileSync(file), file, tool, id, version)
}

function validateProgram(data, file, tool, id, version) {
  const [platform, arch] = id.split("-")
  if (!architectureMatches(data, platform, arch)) {
    throw Error("程序文件与目标平台或架构不符：" + path.basename(file))
  }
  // Go 构建元数据中的入口与发行版本都必须完整匹配，不能把候选版当作正式版。
  const entry = Buffer.from("path\tgithub.com/wcpe/JianManager/apps/" + tool + "\n")
  const full = data.includes(Buffer.from("build\t-tags=jmctl_full"))
  const stamp = Buffer.from("jm-cli[" + version + "]")
  if (!data.includes(entry) || full || !data.includes(stamp)) {
    throw Error("程序入口或版本不符：" + path.basename(file))
  }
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

// 同一份模板同时用于生成和验收，拒绝影响解析、依赖或平台选择的额外字段。
function mainManifest(tool, version) {
  const { template, platforms } = tools[tool]
  const main = JSON.parse(fs.readFileSync(path.join(root, template), "utf8"))
  const name = "@wcpe/" + tool
  const names = platforms.map(id => name + "-" + id)
  if (main.name !== name || main.repository.url !== repository.url ||
      !isDeepStrictEqual(main.bin, { [tool]: "bin/" + tool + ".js" }) ||
      Object.keys(main.optionalDependencies).length !== names.length ||
      !names.every(n => main.optionalDependencies[n] === main.version)) {
    throw Error(name + " 入口、来源或平台清单与对应模板不一致")
  }
  return { ...main, version, optionalDependencies: Object.fromEntries(names.map(n => [n, version])) }
}

function platformManifest(main, id) {
  const [platform, arch] = id.split("-")
  return {
    name: main.name + "-" + id, version: main.version, repository, os: [platform], cpu: [arch],
    description: main.name.slice("@wcpe/".length) + " 的 " + id + " 制品，请安装 " + main.name,
    engines: main.engines, files: ["bin"],
  }
}

function launcherBytes() {
  return Buffer.from(fs.readFileSync(path.join(root, "bin", "jm.js"), "utf8").replace(/\r\n/g, "\n"))
}

function buildPackages({ dist, output, version }) {
  if (!/^\d+\.\d+\.\d+(?:-dev(?:\+g[0-9a-f]+)?|-rc\.(?:0|[1-9]\d*))?$/.test(version)) throw Error("版本号无效")
  const native = []
  const mains = []
  for (const [tool, { platforms }] of Object.entries(tools)) {
    const main = mainManifest(tool, version)
    for (const id of platforms) {
      const [platform] = id.split("-")
      const ext = platform === "win32" ? ".exe" : ""
      const file = tool + "-" + id.replace("win32", "windows").replace("x64", "amd64") + ext
      const dir = path.join(output, tool + "-" + id)
      const manifest = platformManifest(main, id)
      native.push(prepareDir(dir, manifest))
      const source = path.join(dist, file)
      validateExecutable(source, tool, id, version)
      copyExecutable(source, path.join(dir, "bin", tool + ext))
      fs.writeFileSync(path.join(dir, "README.md"),
        "# " + manifest.name + "\n\n由 npm 按平台自动选择。请安装主包 " + main.name + "。\n")
    }
    const dir = path.join(output, tool + "-main")
    mains.push(prepareDir(dir, main))
    const launcher = path.join(dir, main.bin[tool])
    fs.writeFileSync(launcher, launcherBytes(), { mode: 0o755 })
    fs.chmodSync(launcher, 0o755)
    fs.copyFileSync(path.join(root, "README.md"), path.join(dir, "README.md"))
  }
  return [...native, ...mains]
}

// 优先调用 Node 工具链附带的 npm-cli，避免 runner 没有 npm shim 时失败。
function npm(args, cwd, env) {
  const npmCli = [
    path.join(path.dirname(process.execPath), "node_modules/npm/bin/npm-cli.js"),
    path.join(path.dirname(process.execPath), "../lib/node_modules/npm/bin/npm-cli.js"),
    path.join(path.dirname(process.execPath), "../node_modules/npm/bin/npm-cli.js"),
  ].find(fs.existsSync)
  const bundled = Boolean(npmCli)
  const command = bundled ? process.execPath : "npm"
  const argv = bundled ? [npmCli, ...args] : args
  return execFileSync(command, argv,
    { cwd, env, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] })
}

// 仅读取本工具生成的三个标准 tar 文件，不解压到磁盘，也不接受链接、扩展路径或重复条目。
function readPackageTar(data) {
  const tar = require("node:zlib").gunzipSync(data, { maxOutputLength: 256 * 1024 * 1024 })
  const files = new Map()
  const octal = field => {
    const value = field.toString("ascii").replace(/[\0 ]+$/, "")
    if (!/^[0-7]+$/.test(value)) throw Error("归档数字字段无效")
    return Number.parseInt(value, 8)
  }
  for (let offset = 0; offset + 512 <= tar.length;) {
    const header = tar.subarray(offset, offset + 512)
    if (header[0] === 0) {
      if (files.size === 3 && tar.subarray(offset).every(b => b === 0)) return { files, tar }
      break
    }
    const name = header.toString("utf8", 0, 100).split("\0")[0]
    const size = octal(header.subarray(124, 136))
    const checksum = header.reduce((s, byte, i) => s + (i >= 148 && i < 156 ? 32 : byte), 0)
    if (header[156] !== 48 || header[345] !== 0 || checksum !== octal(header.subarray(148, 156)) ||
        !/^package\/(?:package\.json|README\.md|bin\/jm(?:ctl)?(?:\.js|\.exe)?)$/.test(name) ||
        files.has(name) || size <= 0 || offset + 512 + size > tar.length) break
    files.set(name, { header, mode: octal(header.subarray(100, 108)), data: tar.subarray(offset + 512, offset + 512 + size) })
    offset += 512 + Math.ceil(size / 512) * 512
  }
  throw Error("归档条目不完整或存在意外文件")
}

// Windows 上 chmod 不会给 npm pack 写出 POSIX 执行位。仅规范本地新生成的归档。
function normalizePackedExecutable(file, entry) {
  const { tar, files } = readPackageTar(fs.readFileSync(file))
  const program = files.get("package/" + entry.path)
  if (!program || program.data.length !== entry.size) throw Error("归档程序无效")
  if (program.mode === 0o755) return
  const { header } = program
  header.write("0000755\0", 100, "ascii")
  header.fill(32, 148, 156)
  const sum = header.reduce((total, b) => total + b, 0)
  header.write(sum.toString(8).padStart(6, "0") + "\0 ", 148, "ascii")
  fs.writeFileSync(file, require("node:zlib").gzipSync(tar))
}

function validatePackageContents(item, archive) {
  const { files } = readPackageTar(archive)
  const meta = JSON.parse(files.get("package/package.json")?.data.toString("utf8") || "{}")
  const [tool, osName, cpu] = item.name.slice("@wcpe/".length).split("-")
  const ext = !osName ? ".js" : osName === "win32" ? ".exe" : ""
  const entry = "bin/" + tool + ext
  const program = files.get("package/" + entry)
  const bad = () => { throw Error(item.name + " 归档内部身份、依赖或程序摘要不符") }
  const main = mainManifest(tool, item.version)
  const id = osName && osName + "-" + cpu
  const expected = id ? platformManifest(main, id) : main
  if (!program || !files.has("package/README.md") || !isDeepStrictEqual(meta, expected) ||
      (ext !== ".exe" && program.mode !== 0o755) ||
      createHash("sha256").update(program.data).digest("hex") !== item.programSHA256) bad()
  if (id) {
    validateProgram(program.data, entry, tool, id, item.version)
  } else {
    // 已有 Windows 归档仍按原字节验证摘要，只允许同一入口的两种换行。
    const lf = launcherBytes()
    if (!program.data.equals(lf) && !program.data.equals(Buffer.from(lf.toString().replace(/\n/g, "\r\n")))) bad()
  }
}

// 每次只打一个包。npm 11 及以前返回数组，npm 12 按包名返回对象。
function packReceipt(result, manifest) {
  const info = Array.isArray(result)
    ? result.length === 1 && result[0]
    : result && Object.keys(result).length === 1 && result[manifest.name]
  if (!info || info.name !== manifest.name || info.version !== manifest.version ||
      info.filename !== manifest.name.replace("@wcpe/", "wcpe-") + "-" + manifest.version + ".tgz" ||
      !info.integrity || !Array.isArray(info.files)) {
    throw Error("npm 打包回执与预期不符：" + manifest.name)
  }
  return info
}

function packPackages(packages, output, env) {
  const tarDir = path.join(output, "packs")
  fs.mkdirSync(tarDir, { recursive: true })
  const offline = {
    ...Object.fromEntries(Object.entries(env).filter(([key]) =>
      !/^(?:ACTIONS_ID_TOKEN_|NPM_(CONFIG_|ID_TOKEN$|TOKEN$)|GH_TOKEN$|GITHUB_TOKEN$|NODE_AUTH_TOKEN$)/i.test(key))),
    PATH: env.PATH || process.env.PATH || "",
  }
  const packed = packages.map(({ dir, manifest }) => {
    const receipt = JSON.parse(npm(["pack", "--offline", "--json", "--ignore-scripts", "--pack-destination", tarDir], dir, offline))
    const info = packReceipt(receipt, manifest)
    const bin = fs.readdirSync(path.join(dir, "bin"))
    const entry = info.files.find(f => f.path === "bin/" + bin[0])
    if (bin.length !== 1 || !entry || !entry.size) {
      throw Error("归档校验失败：" + manifest.name)
    }
    const file = path.join(tarDir, info.filename)
    if (!entry.path.endsWith(".exe")) normalizePackedExecutable(file, entry)
    const data = fs.readFileSync(file)
    const integrity = "sha512-" + createHash("sha512").update(data).digest("base64")
    const programSHA256 = createHash("sha256").update(fs.readFileSync(path.join(dir, entry.path))).digest("hex")
    const item = { name: info.name, version: info.version, integrity, size: data.length, file, programSHA256 }
    validatePackageContents(item, data)
    return item
  })
  fs.writeFileSync(path.join(tarDir, "manifest.json"), JSON.stringify(packed.map(pkg => ({
    name: pkg.name, version: pkg.version, integrity: pkg.integrity, size: pkg.size,
    file: path.basename(pkg.file), programSHA256: pkg.programSHA256,
  })), null, 2) + "\n")
  return packed
}

function loadPackedPackages(dir, version) {
  const list = JSON.parse(fs.readFileSync(path.join(dir, "manifest.json"), "utf8"))
  if (!Array.isArray(list) || list.length !== 9) throw Error("npm 归档清单必须包含九个包")
  const expected = new Set([
    "@wcpe/jm", "@wcpe/jm-linux-x64", "@wcpe/jm-linux-arm64", "@wcpe/jm-darwin-x64",
    "@wcpe/jm-darwin-arm64", "@wcpe/jm-win32-x64", "@wcpe/jmctl",
    "@wcpe/jmctl-linux-x64", "@wcpe/jmctl-win32-x64",
  ])
  const seen = new Set()
  return list.map(item => {
    if (!item || typeof item.name !== "string" || item.version !== version ||
        typeof item.integrity !== "string" || !/^sha512-[A-Za-z0-9+/]+=*$/.test(item.integrity) ||
        typeof item.file !== "string" || path.basename(item.file) !== item.file ||
        !expected.has(item.name) || seen.has(item.name) ||
        item.file !== item.name.replace("@wcpe/", "wcpe-") + "-" + version + ".tgz") {
      throw Error("npm 归档清单格式无效")
    }
    seen.add(item.name)
    const file = path.join(dir, item.file)
    const data = fs.readFileSync(file)
    const integrity = "sha512-" + createHash("sha512").update(data).digest("base64")
    if (integrity !== item.integrity || data.length !== item.size) throw Error(item.name + " 归档摘要不符")
    validatePackageContents(item, data)
    return { name: item.name, version: item.version, integrity, size: data.length, file, programSHA256: item.programSHA256 }
  }).filter(item => item)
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

async function fetchArchive(url, headers, request) {
  let current = new URL(url)
  for (let redirects = 0; redirects <= 3; redirects++) {
    const res = await request(current.href, {
      headers,
      redirect: "manual",
      signal: AbortSignal.timeout(60000),
    })
    const status = res.status ?? (res.ok ? 200 : 500)
    if (status < 300 || status >= 400) return res
    const location = res.headers?.get?.("location")
    if (!location) throw Error("GitHub 归档重定向缺少位置")
    const next = new URL(location, current)
    if (next.protocol !== "https:" ||
        !(next.hostname === "npm.pkg.github.com" || next.hostname === "github.com" ||
          next.hostname === "objects.githubusercontent.com" ||
          next.hostname === "pkg-containers.githubusercontent.com" ||
          next.hostname.endsWith(".githubusercontent.com") ||
          next.hostname.endsWith(".blob.core.windows.net"))) {
      throw Error("GitHub 归档重定向来源不符")
    }
    headers = next.origin === current.origin ? headers : {}
    current = next
  }
  throw Error("GitHub 归档重定向次数过多")
}

// 对照 npm 注册表的可信发布者记录和 SLSA 来源声明，不能只看同名版本或一次写入成功。
// 固定从公共注册表读取，不跟随包元数据中的任意地址，不向证明服务传递凭据。
async function verifyNpmSource(pkg, item, env, request) {
  const predicateType = "https://slsa.dev/provenance/v1"
  const url = registries.npmjs + "-/npm/v1/attestations/" + pkg.name.replace("/", "%2f") + "@" + pkg.version
  const proof = item.dist?.attestations
  if (item._npmUser?.trustedPublisher?.id !== "github" || proof?.provenance?.predicateType !== predicateType ||
      proof.url?.replace("%2F", "%2f") !== url) throw Error(pkg.name + " 缺少 GitHub OIDC 发布记录或来源证明")
  if (env.JM_NPM_BOOTSTRAP === "1" && !item._npmUser.trustedPublisher.oidcConfigId) {
    throw Error(pkg.name + " 首发缺少可追溯的 OIDC 配置标识")
  }
  const res = await request(url, { redirect: "error", signal: AbortSignal.timeout(30000) })
  if (!res.ok) throw Error(pkg.name + " 暂时无法读取来源证明")
  const evidence = (await res.json()).attestations?.find(entry => entry.predicateType === predicateType)
  const payload = evidence?.bundle?.dsseEnvelope?.payload
  if (!payload) throw Error(pkg.name + " 无有效的来源声明")
  const statement = JSON.parse(Buffer.from(payload, "base64").toString("utf8"))
  const def = statement.predicate?.buildDefinition
  const workflow = def?.externalParameters?.workflow
  const source = "https://github.com/wcpe/JianManager"
  const name = "pkg:npm/" + pkg.name.replace("@", "%40") + "@" + pkg.version
  const hash = Buffer.from(pkg.integrity.slice("sha512-".length), "base64").toString("hex")
  if (statement.predicateType !== predicateType || !/^[0-9a-f]{40}$/.test(env.GITHUB_SHA) ||
      workflow?.repository !== source || workflow.path !== ".github/workflows/release.yml" ||
      workflow.ref !== env.GITHUB_REF || workflow.ref !== "refs/tags/v" + pkg.version ||
      !statement.subject?.some(s => s.name === name && s.digest?.sha512 === hash) ||
      !def.resolvedDependencies?.some(d => d.uri === "git+" + source + "@" + workflow.ref &&
        d.digest?.gitCommit === env.GITHUB_SHA)) throw Error(pkg.name + " 的来源、版本、提交或摘要不匹配")
}

async function publishedIntegrity(pkg, registry, env, request = fetch, verify = false) {
  const endpoint = registries[registry] + pkg.name.replace("/", "%2f")
  const headers = registry === "github" ? { authorization: "Bearer " + env.NODE_AUTH_TOKEN } : {}
  const res = await request(endpoint, { headers, redirect: "error", signal: AbortSignal.timeout(30000) })
  if (res.status === 404) return null
  if (!res.ok) throw Error(pkg.name + " 无法核验已发布版本，HTTP " + res.status)
  const { versions, "dist-tags": tags } = await res.json()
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
  if (verify) {
    if (tags?.latest !== pkg.version) throw Error(pkg.name + " 的 latest 未指向本次发行，请核对标签")
    if (registry === "npmjs") await verifyNpmSource(pkg, item, env, request)
  }
  // GitHub Packages 的旧元数据可能缺 SRI。只能从同一注册表取原件，且不给重定向站点授权。
  if (registry === "github" && !item.dist?.integrity && item.dist?.tarball) {
    const url = new URL(item.dist.tarball)
    if (url.origin !== new URL(registries.github).origin) throw Error("GitHub 归档来源不符")
    const archive = await fetchArchive(url.href, headers, request)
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

function verifyReleasePrograms(packs, assets) {
  for (const pkg of packs) {
    const [tool, osName, arch] = pkg.name.slice("@wcpe/".length).split("-")
    if (!osName) continue
    const file = [tool, osName.replace("win32", "windows"), arch.replace("x64", "amd64")].join("-") +
      (osName === "win32" ? ".exe" : "")
    const matches = assets.filter(a => a.name === file)
    if (matches.length !== 1 || matches[0].digest !== "sha256:" + pkg.programSHA256) {
      throw Error(pkg.name + " 与正式 Release 的程序摘要不一致")
    }
  }
}

async function publishAll(packs, lookup, publish, wait = pause, verifyTag = () => {}) {
  const pending = []
  const skipped = []
  const main = p => Number(p.name === "@wcpe/jm" || p.name === "@wcpe/jmctl")
  for (const pkg of [...packs].sort((a, b) => main(a) - main(b))) {
    const existing = await lookup(pkg, true)
    if (existing === null) pending.push(pkg)
    else if (existing !== pkg.integrity) throw Error(pkg.name + " 同版本内容冲突，停止发布")
    else {
      skipped.push(pkg)
      console.log("跳过相同归档", pkg.name, pkg.version)
    }
  }
  for (const pkg of pending) {
    // 再次检查上传窗口中出现的新版本或同名包，绝不覆盖。
    const before = await lookup(pkg, true)
    if (before !== null && before !== pkg.integrity) throw Error(pkg.name + " 同版本内容冲突，停止发布")
    if (before === null) {
      // 首轮预检时复用的平台包也可能在补发期间消失。主包一旦可见就会引用它们。
      if (main(pkg)) {
        for (const platform of packs) {
          if (platform.name.startsWith(pkg.name + "-") && await lookup(platform, true) !== platform.integrity) {
            throw Error(platform.name + " 平台包回执发生变化，停止发布主包")
          }
        }
      }
      await verifyTag()
      await publish(pkg)
      await verifyTag()
    } else skipped.push(pkg)
    // 每个新包的完整回执都要先于下一个包。元数据延迟时只重试读取。
    for (const delay of [0, 1000, 2000, 4000, 8000, 16000]) {
      if (delay) await wait(delay)
      let digest
      try {
        digest = await lookup(pkg, true)
      } catch (error) {
        if (delay === 16000) throw error
        continue
      }
      if (digest === pkg.integrity) break
      if (digest !== null || delay === 16000) throw Error(pkg.name + " 发布后摘要无法核实，停止后续发布")
    }
  }
  return { published: pending.filter(pkg => !skipped.includes(pkg)), skipped }
}

async function main() {
  const options = parseArgs(process.argv.slice(2))
  if (options.publish && !options.dryRun && !options.packsDir) throw Error("正式发布必须复用已核验的 --packs-dir")
  const version = resolveVersion()
  const output = path.join(repo, ".tmp/jm-npm-build")
  const packages = options.packsDir
    ? loadPackedPackages(options.packsDir, version)
    : buildPackages({ version, dist: path.join(repo, "dist"), output })
  console.log("已生成", packages.length, "个包，版本", version)
  if (!options.publish && !options.dryRun) return
  const packs = options.packsDir ? packages : packPackages(packages, output, process.env)
  for (const pkg of packs) console.log(pkg.name, pkg.version, pkg.integrity)
  if (options.dryRun) {
    console.log("本地归档已验证，未连接发布仓库")
    return
  }
  const { registry } = options
  const env = publishEnv(registry, version, process.env)
  // 只向独立的只读检查进程提供 GitHub 授权。npmjs 子进程不继承 GH_TOKEN。
  const { PATH, HOME, GITHUB_REPOSITORY, GITHUB_REF, GITHUB_SHA, GH_TOKEN } = process.env
  if (!GH_TOKEN) throw Error("缺少 GitHub Release 只读核验授权")
  const guard = {
    cwd: repo, encoding: "utf8",
    env: { PATH, HOME, GITHUB_REPOSITORY, GITHUB_REF, GITHUB_SHA, GH_TOKEN },
  }
  const verifyTag = () => execFileSync("bash", ["scripts/verify-release-tag.sh"], guard)
  verifyTag()
  const release = JSON.parse(execFileSync("gh", ["api", "repos/" + GITHUB_REPOSITORY + "/releases/tags/v" + version], guard))
  if (release.draft !== false || release.prerelease !== false || release.tag_name !== "v" + version) throw Error("未确认正式 Release")
  verifyReleasePrograms(packs, release.assets)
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
    // 首次写入前也核对已存在的版本，避免混入手工上传的同摘要包。
    const lookup = (pkg, verify) => publishedIntegrity(pkg, registry, env, fetch, verify)
    const result = await publishAll(packs, lookup, async pkg => {
      console.log("发布", registry, pkg.name, pkg.version)
      npm(publishArgs(pkg, registry), temp, env)
      console.log("已提交，等待回执", pkg.name)
    }, pause, verifyTag)
    // 元数据和来源证明可能晚于上传。只重试读取，不再写入注册表。
    for (const pkg of packs) {
      for (const delay of [0, 2000, 5000, 10000, 20000]) {
        if (delay) await pause(delay)
        try {
          const digest = await publishedIntegrity(pkg, registry, env, fetch, true)
          if (digest !== pkg.integrity) throw Error(pkg.name + " 最终归档校验失败")
          break
        } catch (error) {
          if (delay === 20000) throw error
        }
      }
    }
    verifyTag()
    console.log(process.env.JM_NPM_BOOTSTRAP === "1" ? "首发逐包核对完成" : "逐包核对完成",
      registry, "已发布", result.published.length, "已复用", result.skipped.length)
  } finally {
    fs.rmSync(temp, { recursive: true, force: true })
  }
}

module.exports = { verifyReleasePrograms, tools, buildPackages, packReceipt, packPackages, loadPackedPackages, validateExecutable, publishAll, publishEnv, publishedIntegrity, publishArgs, parseArgs, npm }
if (require.main === module) {
  main().catch(err => {
    console.error("npm 制品处理失败：", err.message)
    process.exitCode = 1
  })
}
