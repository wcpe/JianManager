"use strict"

const assert = require("node:assert/strict")
const { execFileSync, spawnSync } = require("node:child_process")
const { createHash } = require("node:crypto")
const fs = require("node:fs")
const os = require("node:os")
const path = require("node:path")
const test = require("node:test")

const root = path.resolve(__dirname, "..")
const version = "1.2.3"
test("GitHub Packages 发布后检查覆盖九包、三镜像、权限和同版索引", () => {
  const { checkGithubPackages } = require("./check-github-packages.js")
  const routes = new Set()
  const read = route => {
    routes.add(route)
    if (route.endsWith("/versions?per_page=100")) {
      return [{ name: version, metadata: { container: { tags: [version, "v" + version, "latest"] } } }]
    }
    return { repository: { full_name: "wcpe/JianManager" }, visibility: "public" }
  }
  assert.deepEqual(checkGithubPackages(version, read), [])
  assert.equal(routes.size, 24)
  const bad = checkGithubPackages(version, route => {
    if (route.endsWith("/jmctl")) throw Error("offline")
    if (route.endsWith("/jm-win32-x64")) return { visibility: "private" }
    if (route.includes("/jianmanager-worker/versions") || route.includes("/jm-linux-x64/versions")) return []
    return read(route)
  })
  assert.equal(bad.length, 5)
})
test("首次接入只准备独立候选包，候选版不能进入正式发布", () => {
  const { prepare } = require("./prepare-first-release.js")
  for (const v of [version, "v" + version, version + "-rc.01", "../outside"]) {
    assert.throws(() => prepare(v), /候选版本/)
  }
  assert.throws(() => publishEnv("npmjs", version + "-rc.0", {}), /正式版本/)
})
const repository = "git+https://github.com/wcpe/JianManager.git"
const matrix = {
  jm: ["linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64", "win32-x64"],
  jmctl: ["linux-x64", "win32-x64"],
}

test("两份主包使用 wcpe 作用域、明确原仓库并完整锁定平台", () => {
  for (const [tool, platforms] of Object.entries(matrix)) {
    const pkg = require(path.join(root, tool === "jm" ? "package.json" : "jmctl.json"))
    assert.equal(pkg.name, "@wcpe/" + tool)
    assert.equal(pkg.repository.url, repository)
    assert.deepEqual(pkg.bin, { [tool]: "bin/" + tool + ".js" })
    assert.deepEqual(pkg.optionalDependencies, Object.fromEntries(
      platforms.map(id => ["@wcpe/" + tool + "-" + id, pkg.version]),
    ))
  }
})

const { buildPackages, packPackages, loadPackedPackages, publishAll, publishEnv, parseArgs, npm, publishedIntegrity, publishArgs } = require("./build-npm-packages.js")

function syntheticBinary(tool, id) {
  const [platform, arch] = id.split("-")
  let data
  if (platform === "linux") {
    data = Buffer.alloc(64)
    Buffer.from([0x7f, 0x45, 0x4c, 0x46, 2, 1]).copy(data)
    data.writeUInt16LE(arch === "x64" ? 62 : 183, 18)
  } else if (platform === "win32") {
    data = Buffer.alloc(128)
    data[0] = 0x4d; data[1] = 0x5a
    data.writeUInt32LE(64, 0x3c)
    Buffer.from("PE\0\0").copy(data, 64)
    data.writeUInt16LE(0x8664, 68)
  } else {
    data = Buffer.alloc(64)
    data.writeUInt32LE(0xfeedfacf, 0)
    data.writeUInt32LE(arch === "x64" ? 0x01000007 : 0x0100000c, 4)
  }
  return Buffer.concat([data, Buffer.from("path\tgithub.com/wcpe/JianManager/apps/" + tool + "\njm-cli[" + version + "]")])
}

function fixture(t) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "jm npm 测试 "))
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }))
  const dist = path.join(tmp, "dist")
  fs.mkdirSync(dist)
  for (const [tool, platforms] of Object.entries(matrix)) {
    for (const platform of platforms) {
      const name = platform.replace("win32", "windows").replace("x64", "amd64")
      const ext = platform.startsWith("win32-") ? ".exe" : ""
      fs.writeFileSync(path.join(dist, tool + "-" + name + ext), syntheticBinary(tool, platform), { mode: 0o644 })
    }
  }
  return { tmp, dist, output: path.join(tmp, "output"), version }
}

test("两个入口从同一个发行目录制包，分包名称与实际制品对应", t => {
  const opts = fixture(t)
  const packages = buildPackages(opts)
  assert.equal(packages.length, 9)
  const packed = packPackages(packages, opts.output, { npm_config_cache: path.join(opts.tmp, "cache") })
  const loaded = loadPackedPackages(path.join(opts.output, "packs"), version)
  assert.deepEqual(loaded.map(item => item.name), packed.map(item => item.name))
  const manifestPath = path.join(opts.output, "packs", "manifest.json")
  const manifest = JSON.parse(fs.readFileSync(manifestPath))
  // 模拟恢复后重算了外部清单，不能让新摘要掩盖错包、错误平台或混入的候选版。
  const { gunzipSync, gzipSync } = require("node:zlib")
  const mutate = (index, oldText, newText) => {
    const file = packed[index].file
    const original = fs.readFileSync(file)
    const content = gunzipSync(original)
    const pos = content.indexOf(oldText)
    assert.ok(pos >= 0)
    assert.equal(oldText.length, newText.length)
    content.write(newText, pos)
    const archive = gzipSync(content)
    const row = { ...manifest[index], size: archive.length,
      integrity: "sha512-" + createHash("sha512").update(archive).digest("base64") }
    const changed = manifest.slice()
    changed[index] = row
    fs.writeFileSync(file, archive)
    fs.writeFileSync(manifestPath, JSON.stringify(changed))
    try { assert.throws(() => loadPackedPackages(path.dirname(file), version)) }
    finally { fs.writeFileSync(file, original) }
  }
  mutate(0, '"version": "1.2.3"', '"version": "1.2.4"')
  mutate(0, '"linux"', '"win32"')
  mutate(0, 'jm-cli[1.2.3]', 'jm-cli[1.2.4]')
  mutate(0, '@wcpe/jm-linux-x64', '@wcpe/jm-linux-x86')
  mutate(7, '"@wcpe/jm-linux-x64": "1.2.3"', '"@wcpe/jm-linux-x64": "1.2.4"')
  mutate(7, '#!/usr/bin/env node', '#!/usr/bin/env ruby')
  // 保持文件长度和 tar 头不变，模拟仅包内模块入口发生变化。
  const replaceMetadata = (index, patch) => {
    const content = gunzipSync(fs.readFileSync(packed[index].file))
    const start = content.indexOf('{\n  "name":')
    assert.ok(start >= 0)
    const original = content.subarray(start, content.indexOf(0, start)).toString("utf8")
    const replacement = JSON.stringify({ ...JSON.parse(original), ...patch })
    assert.ok(replacement.length <= original.length)
    mutate(index, original, replacement.padEnd(original.length))
  }
  replaceMetadata(0, { exports: { ".": "./bin/jm" } })
  replaceMetadata(0, { libc: ["musl"] })
  replaceMetadata(0, { main: "stale.js" })
  replaceMetadata(7, { type: "module" })
  manifest[0].file = "wrong.tgz"
  fs.writeFileSync(manifestPath, JSON.stringify(manifest))
  assert.throws(() => loadPackedPackages(path.join(opts.output, "packs"), version), /格式无效/)
  for (const { manifest, dir } of packages) {
    const json = JSON.parse(fs.readFileSync(path.join(dir, "package.json")))
    assert.deepEqual(json, manifest)
    assert.equal(json.version, version)
    assert.equal(json.repository.url, repository)
    assert.equal(json.scripts, undefined)
    const [tool, platform, arch] = json.name.slice("@wcpe/".length).split("-")
    if (!platform) {
      assert.equal(Object.keys(json.optionalDependencies).length, matrix[tool].length)
      assert.deepEqual([...new Set(Object.values(json.optionalDependencies))], [version])
      assert.ok(fs.existsSync(path.join(dir, json.bin[tool])))
    } else {
      assert.deepEqual(json.os, [platform])
      assert.deepEqual(json.cpu, [arch])
      const bin = path.join(dir, "bin", tool + (platform === "win32" ? ".exe" : ""))
      assert.ok(fs.readFileSync(bin).includes(Buffer.from("github.com/wcpe/JianManager/apps/" + tool)))
      assert.ok(fs.readFileSync(bin).includes(Buffer.from(version)))
      if (process.platform !== "win32") assert.ok(fs.statSync(bin).mode & 0o111)
    }
  }
  const missing = path.join(opts.dist, "jmctl-linux-amd64")
  fs.writeFileSync(missing, "")
  assert.throws(() => buildPackages(opts), /jmctl-linux-amd64/)
  fs.unlinkSync(missing)
  fs.writeFileSync(missing, syntheticBinary("jmctl", "linux-x64"))
  fs.writeFileSync(path.join(opts.dist, "jm-linux-amd64"), syntheticBinary("jmctl", "linux-x64"))
  assert.throws(() => buildPackages(opts), /入口或版本|平台或架构/)
})

test("使用主包和原生分包归档做离线安装，校验参数、退出码、来源标识和版本一致性", t => {
  const opts = fixture(t)
  const fixtureCode = [
    "package main", 'import ("os";"fmt")',
    'var stamp = "path\\tgithub.com/wcpe/JianManager/apps/jm\\njm-cli[1.2.3]"',
    'const identity = "github.com/wcpe/JianManager/apps/jm"',
    'const buildVersion = "1.2.3"',
    'func main() { if stamp == "" { panic("missing") }; fmt.Print(identity, buildVersion, os.Getenv("JIANMANAGER_CLI_SOURCE"), "|", os.Args[1], "|", os.Args[2]); os.Exit(17) }',
  ].join("\n")
  const id = process.platform + "-" + process.arch
  for (const [tool, platforms] of Object.entries(matrix)) {
    if (!platforms.includes(id)) continue
    const source = path.join(opts.tmp, tool + ".go")
    const bin = path.join(opts.tmp, tool + (process.platform === "win32" ? ".exe" : ""))
    fs.writeFileSync(source, fixtureCode.replaceAll("apps/jm", "apps/" + tool))
    execFileSync("go", ["build", "-ldflags", "-s -w", "-o", bin, path.basename(source)], {
      cwd: opts.tmp, env: { ...process.env, GOWORK: "off", GOPROXY: "off", CGO_ENABLED: "0" },
    })
    const file = tool + "-" + id.replace("win32", "windows").replace("x64", "amd64")
    const artifact = path.join(opts.dist, file + (process.platform === "win32" ? ".exe" : ""))
    fs.copyFileSync(bin, artifact)
    fs.chmodSync(artifact, 0o644) // 下载后的 Actions 制品丢失可执行位。
  }
  const env = { ...process.env, npm_config_cache: path.join(opts.tmp, "cache"), npm_config_offline: "true" }
  const packs = packPackages(buildPackages(opts), opts.output, env)
  assert.equal(packs.length, 9)
  for (const item of packs) {
    assert.match(item.integrity, /^sha512-/)
    if (!item.name.includes("win32")) {
      const files = execFileSync("tar", ["-tvzf", item.file], { encoding: "utf8" })
      assert.match(files, /^-rwxr-xr-x.*package\/bin\/jm/m)
    }
  }
  assert.deepEqual(loadPackedPackages(path.dirname(packs[0].file), version), packs)
  for (const [tool, platforms] of Object.entries(matrix)) {
    const name = "@wcpe/" + tool
    const prefix = path.join(opts.tmp, "安装 " + tool)
    fs.mkdirSync(prefix)
    const launcher = path.join(opts.output, tool + "-main", "bin", tool + ".js")
    const missing = spawnSync(process.execPath, [launcher], { cwd: prefix, encoding: "utf8" })
    assert.equal(missing.status, 1)
    assert.ok(missing.stderr.includes(name))
    if (!platforms.includes(id)) continue
    const archives = packs.filter(pkg => [name, name + "-" + id].includes(pkg.name)).map(pkg => pkg.file)
    assert.equal(archives.length, 2)
    npm(["install", "--prefix", prefix, "--offline", "--ignore-scripts", "--no-audit", "--no-fund", ...archives], prefix, env)
    const main = path.join(prefix, "node_modules", name)
    const native = path.join(prefix, "node_modules", name + "-" + id)
    const args = ["one two", "参数"]
    const check = () => spawnSync(process.execPath, [path.join(main, "bin", tool + ".js"), ...args],
      { cwd: prefix, encoding: "utf8" })
    const result = check()
    assert.equal(result.status, 17, result.stderr)
    assert.equal(result.stdout, "github.com/wcpe/JianManager/apps/" + tool + "1.2.3npm|one two|参数")
    const shim = path.join(prefix, "node_modules", ".bin", tool + (process.platform === "win32" ? ".cmd" : ""))
    assert.ok(fs.existsSync(shim))
    if (process.platform !== "win32") fs.accessSync(shim, fs.constants.X_OK)
    const meta = path.join(native, "package.json")
    const wrong = JSON.parse(fs.readFileSync(meta))
    wrong.version = "0.0.1"
    fs.writeFileSync(meta, JSON.stringify(wrong))
    assert.equal(check().status, 1)
  }
})

test("发布前检查全部包，遇到同版本异内容时拒绝，重跑只补缺失且主包最后", async () => {
  const packs = ["jm-linux-x64", "jmctl-win32-x64", "jm", "jmctl"].map(
    s => ({ name: "@wcpe/" + s, integrity: "sha512-" + s, version }),
  )
  let sent = []
  await assert.rejects(publishAll(packs, async p => p === packs[3] ? "different" : null,
    async p => sent.push(p.name)), /冲突/)
  assert.deepEqual(sent, [])
  const remote = new Map([[packs[0].name, packs[0].integrity]])
  const lookup = async p => remote.get(p.name) || null
  await assert.rejects(publishAll(packs, lookup, async () => { throw Error("rejected") }), /rejected/)
  assert.equal(remote.size, 1)
  const push = async p => { sent.push(p.name); remote.set(p.name, p.integrity) }
  let firstCheck = true
  await publishAll(packs, async p => {
    if (p === packs[1] && remote.has(p.name) && firstCheck) {
      firstCheck = false
      return null
    }
    return lookup(p)
  }, push, async () => {})
  assert.equal(firstCheck, false)
  assert.deepEqual(sent, packs.slice(1).map(p => p.name))
  sent = []
  await publishAll(packs, lookup, push)
  assert.deepEqual(sent, [])
  await assert.rejects(publishAll(packs, async () => null, async () => {}, async () => {}), /摘要无法核实/)
})

test("复用同版归档也必须核对每个包的 latest、OIDC、来源工作流与提交", async () => {
  const sha = "b".repeat(40)
  const hash = createHash("sha512").update("fixture").digest()
  const pkg = { name: "@wcpe/jm", version, integrity: "sha512-" + hash.toString("base64") }
  const env = { GITHUB_SHA: sha, GITHUB_REF: "refs/tags/v" + version }
  const predicateType = "https://slsa.dev/provenance/v1"
  const url = "https://registry.npmjs.org/-/npm/v1/attestations/@wcpe%2fjm@" + version
  const metadata = { "dist-tags": { latest: version }, versions: { [version]: {
    _npmUser: { trustedPublisher: { id: "github" } },
    dist: { integrity: pkg.integrity, attestations: { url, provenance: { predicateType } } },
  } } }
  const workflow = { repository: "https://github.com/wcpe/JianManager", path: ".github/workflows/release.yml", ref: env.GITHUB_REF }
  const statement = { predicateType, subject: [{ name: "pkg:npm/%40wcpe/jm@" + version, digest: { sha512: hash.toString("hex") } }],
    predicate: { buildDefinition: { externalParameters: { workflow },
      resolvedDependencies: [{ uri: "git+" + workflow.repository + "@" + workflow.ref, digest: { gitCommit: sha } }] } } }
  const lookup = () => publishedIntegrity(pkg, "npmjs", env, async input => ({
    ok: true, json: async () => input !== url ? metadata : {
      attestations: [{ predicateType, bundle: { dsseEnvelope: { payload: Buffer.from(JSON.stringify(statement)).toString("base64") } } }],
    },
  }), true)
  assert.equal(await lookup(), pkg.integrity)
  env.JM_NPM_BOOTSTRAP = "1"
  await assert.rejects(lookup, /OIDC/)
  metadata.versions[version]._npmUser.trustedPublisher.oidcConfigId = "fixture"
  assert.equal(await lookup(), pkg.integrity)
  for (const [obj, key, value] of [[metadata["dist-tags"], "latest", "0.0.1"], [workflow, "path", "other"],
    [workflow, "repository", "https://example.org/other"], [workflow, "ref", "refs/heads/main"],
    [statement.subject[0].digest, "sha512", "0"], [env, "GITHUB_SHA", "a".repeat(40)],
    [metadata.versions[version], "_npmUser", {}], [metadata.versions[version].dist, "attestations", {}]]) {
    const saved = obj[key]
    obj[key] = value
    await assert.rejects(lookup)
    obj[key] = saved
  }
})

test("publishAll 返回实际发布和幂等跳过的清单", async () => {
  const packs = [
    { name: "@wcpe/jm-linux-x64", integrity: "sha512-a", version },
    { name: "@wcpe/jm", integrity: "sha512-b", version },
  ]
  const sent = []
  const remote = new Map([[packs[0].name, packs[0].integrity]])
  const result = await publishAll(packs, async pkg => remote.get(pkg.name) || null,
    async pkg => { sent.push(pkg.name); remote.set(pkg.name, pkg.integrity) }, async () => {})
  assert.deepEqual(result.skipped.map(pkg => pkg.name), [packs[0].name])
  assert.deepEqual(result.published.map(pkg => pkg.name), [packs[1].name])
  assert.deepEqual(sent, [packs[1].name])
})

test("严格区分 npm OIDC 和 GitHub Packages 认证，错误选项、非正式标签不得发布", () => {
  const env = {
    GITHUB_ACTIONS: "true", GITHUB_REPOSITORY: "wcpe/JianManager", GITHUB_REF: "refs/tags/v" + version,
    NODE_AUTH_TOKEN: "test-value", NPM_TOKEN: "test-value", NPM_CONFIG_REGISTRY: "https://invalid.example",
    NPM_ID_TOKEN: "test-value", GITHUB_TOKEN: "test-value",
    ACTIONS_ID_TOKEN_REQUEST_URL: "https://oidc.example", ACTIONS_ID_TOKEN_REQUEST_TOKEN: "test-value",
  }
  const a = publishEnv("npmjs", version, env)
  assert.equal(a.NODE_AUTH_TOKEN, undefined)
  assert.equal(a.NPM_TOKEN, undefined)
  assert.equal(a.NPM_ID_TOKEN, undefined)
  assert.equal(a.NPM_CONFIG_REGISTRY, undefined)
  assert.equal(a.ACTIONS_ID_TOKEN_REQUEST_URL, env.ACTIONS_ID_TOKEN_REQUEST_URL)
  const b = publishEnv("github", version, env)
  assert.equal(b.NODE_AUTH_TOKEN, env.NODE_AUTH_TOKEN)
  assert.equal(b.ACTIONS_ID_TOKEN_REQUEST_TOKEN, undefined)
  assert.equal(b.NPM_ID_TOKEN, undefined)
  assert.throws(() => publishEnv("github", version, { ...env, NODE_AUTH_TOKEN: "" }))
  assert.throws(() => publishEnv("npmjs", version, { ...env, ACTIONS_ID_TOKEN_REQUEST_URL: "" }))
  assert.throws(() => publishEnv("npmjs", version, { ...env, GITHUB_REF: "refs/heads/master" }))
  assert.throws(() => publishEnv("npmjs", "0.0.0-dev", env))
  assert.throws(() => parseArgs(["--publish", "--dryrun"]))
  assert.throws(() => parseArgs(["--registry", "https://invalid.example"]))
  assert.equal(parseArgs(["--publish", "--dry-run", "--registry", "github"]).dryRun, true)
})

test("注册表固定、元数据严格核验、GitHub 凭据仅发送给 npm.pkg.github.com", async () => {
  const pkg = { name: "@wcpe/jm", version, file: "jm.tgz" }
  const env = { NODE_AUTH_TOKEN: "test-value" }
  const registryRead = async (registry, status, body) => publishedIntegrity(pkg, registry, env, async (url, options) => {
    const github = registry === "github"
    assert.equal(url, (github ? "https://npm.pkg.github.com/" : "https://registry.npmjs.org/") + "@wcpe%2fjm")
    assert.equal(options.headers.authorization, github ? "Bearer test-value" : undefined)
    assert.equal(options.redirect, "error")
    return { status, ok: status === 200, json: async () => body }
  })
  for (const registry of ["npmjs", "github"]) {
    assert.equal(await registryRead(registry, 404), null)
    assert.equal(await registryRead(registry, 200, { versions: {} }), null)
    assert.equal(await registryRead(registry, 200, { versions: { "1.2.2": {}, "1.2.4-preview": {} } }), null)
    await assert.rejects(registryRead(registry, 200, { versions: { "1.2.10": {} } }), /更高版本/)
    assert.equal(await registryRead(registry, 200, {
      versions: { [version]: { dist: { integrity: "sha512-sample" } } },
    }), "sha512-sample")
    await assert.rejects(registryRead(registry, 403), /403/)
    await assert.rejects(registryRead(registry, 200, { versions: { [version]: {} } }), /摘要/)
    const args = publishArgs(pkg, registry)
    assert.equal(args[1], pkg.file)
    assert.equal(args[args.indexOf("--registry") + 1],
      registry === "github" ? "https://npm.pkg.github.com/" : "https://registry.npmjs.org/")
    assert.equal(args.includes("--provenance"), registry === "npmjs")
    assert.ok(args.includes("--ignore-scripts"))
    assert.ok(!args.includes(env.NODE_AUTH_TOKEN))
  }
})

test("GitHub 未提供 SRI 时只允许同站归档，复核长度与 SHA-512", async () => {
  const bytes = Buffer.from("fixture")
  const pkg = { name: "@wcpe/jm", version, size: bytes.length }
  const read = tarball => publishedIntegrity(pkg, "github", { NODE_AUTH_TOKEN: "test-value" }, async url => {
    assert.equal(new URL(url).origin, "https://npm.pkg.github.com")
    if (url === tarball) return { ok: true, body: [bytes] }
    return { ok: true, json: async () => ({ versions: { [version]: { dist: { tarball } } } }) }
  })
  const url = "https://npm.pkg.github.com/download/@wcpe/jm/fixture"
  assert.equal(await read(url), "sha512-" + createHash("sha512").update(bytes).digest("base64"))
  await assert.rejects(read("https://registry.example/fixture"), /归档/)
  pkg.size--
  await assert.rejects(read(url), /长度/)
})

test("GitHub 归档允许受限 HTTPS 重定向并清除跨域凭据", async () => {
  const bytes = Buffer.from("redirect-fixture")
  const pkg = { name: "@wcpe/jm", version, size: bytes.length }
  const source = "https://npm.pkg.github.com/download/@wcpe/jm/fixture"
  const target = "https://objects.githubusercontent.com/jm-fixture"
  let calls = []
  const result = await publishedIntegrity(pkg, "github", { NODE_AUTH_TOKEN: "secret" }, async (url, options) => {
    calls.push({ url, authorization: options.headers.authorization })
    if (url === "https://npm.pkg.github.com/@wcpe%2fjm") {
      return { status: 200, ok: true, json: async () => ({ versions: { [version]: { dist: { tarball: source } } } }) }
    }
    if (url === source) return { status: 302, ok: false, headers: { get: name => name === "location" ? target : null } }
    return { status: 200, ok: true, body: [bytes] }
  })
  assert.equal(result, "sha512-" + createHash("sha512").update(bytes).digest("base64"))
  assert.equal(calls.at(-1).authorization, undefined)
  await assert.rejects(publishedIntegrity(pkg, "github", { NODE_AUTH_TOKEN: "secret" }, async (url, options) => {
    if (url.endsWith("@wcpe%2fjm")) return { status: 200, ok: true, json: async () => ({ versions: { [version]: { dist: { tarball: source } } } }) }
    return { status: 302, ok: false, headers: { get: () => "http://evil.example/file" } }
  }), /来源不符/)
})

test("正式包拒绝混入同版本候选程序、其他版本或 full", t => {
  const opts = fixture(t)
  for (const [tool, platforms] of Object.entries(matrix)) {
    for (const id of platforms) {
      const file = path.join(opts.dist, tool + "-" + id.replace("win32", "windows").replace("x64", "amd64") + (id.startsWith("win32") ? ".exe" : ""))
      const bin = syntheticBinary(tool, id)
      for (const other of [version + "-rc.0", "1" + version]) {
        fs.writeFileSync(file, Buffer.from(bin.toString("latin1").replaceAll(version, other), "latin1"))
        assert.throws(() => buildPackages(opts), /入口或版本/)
      }
      if (tool === "jmctl") {
        fs.writeFileSync(file, Buffer.concat([bin, Buffer.from("build\t-tags=jmctl_full\n")]))
        assert.throws(() => buildPackages(opts), /入口或版本/)
      }
      fs.writeFileSync(file, bin)
    }
  }
})

test("首个平台包缺少可信回执时停止所有后续写入", async () => {
  const packs = ["jm-linux-x64", "jm"].map(name => ({ name, version, integrity: "sha512-example" }))
  const uploaded = new Set()
  await assert.rejects(publishAll(packs, async (pkg, verify) => {
    if (!uploaded.has(pkg)) return null
    if (verify) throw Error("missing provenance")
    return pkg.integrity
  }, async pkg => uploaded.add(pkg), async () => {}), /missing provenance/)
  assert.deepEqual([...uploaded], [packs[0]])
})

test("远端标签在首个分包上传后改指，终止其余写入", async () => {
  const list = ["jm-linux-x64", "jm-linux-arm64", "jm"].map(n => ({ name: "@wcpe/" + n, version, integrity: n }))
  const written = new Set()
  const checkTag = () => { if (written.size) throw Error("标签已变化") }
  await assert.rejects(publishAll(list, async pkg => written.has(pkg) ? pkg.integrity : null,
    async pkg => written.add(pkg), async () => {}, checkTag), /标签已变化/)
  assert.deepEqual([...written], [list[0]])
})

test("平台程序必须与正式发行文件一一对应", () => {
  const { verifyReleasePrograms } = require("./build-npm-packages.js")
  const packs = [{ name: "@wcpe/jm" }, { name: "@wcpe/jm-win32-x64", programSHA256: "a".repeat(64) }]
  const asset = { name: "jm-windows-amd64.exe", digest: "sha256:" + "a".repeat(64) }
  verifyReleasePrograms(packs, [asset])
  for (const assets of [[], [asset, asset], [{ ...asset, digest: "sha256:" + "b".repeat(64) }]]) {
    assert.throws(() => verifyReleasePrograms(packs, assets), /正式 Release/)
  }
})

test("共享启动器在 LF 与 CRLF 检出时生成相同 LF 字节", t => {
  const temp = fixture(t)
  const local = path.join(temp.tmp, "jm-npm")
  fs.mkdirSync(path.join(local, "scripts"), { recursive: true })
  fs.writeFileSync(path.join(local, "scripts", "build-npm-packages.js"), fs.readFileSync(path.join(__dirname, "build-npm-packages.js")))
  fs.mkdirSync(path.join(local, "bin"))
  for (const name of ["package.json", "jmctl.json", "README.md"]) fs.copyFileSync(path.join(root, name), path.join(local, name))
  const copy = require(path.join(local, "scripts", "build-npm-packages.js"))
  const source = path.join(local, "bin", "jm.js")
  const lf = fs.readFileSync(path.join(root, "bin", "jm.js"), "utf8").replace(/\r\n/g, "\n")
  fs.writeFileSync(source, lf.replace(/\n/g, "\r\n"))
  const packs = copy.buildPackages(temp)
  for (const tool of ["jm", "jmctl"]) {
    assert.equal(fs.readFileSync(path.join(temp.output, tool + "-main", "bin", tool + ".js"), "utf8"), lf)
  }
  copy.packPackages(packs, temp.output, process.env)
  fs.writeFileSync(source, lf)
  assert.equal(copy.loadPackedPackages(path.join(temp.output, "packs"), version).length, 9)
  fs.writeFileSync(source, lf.replace(/\n/g, "\r\n"))
  assert.equal(copy.loadPackedPackages(path.join(temp.output, "packs"), version).length, 9)
})

test("npm pack 只接受单个预期包的数组或按包名索引的回执", () => {
  const { packReceipt } = require("./build-npm-packages.js")
  const manifest = { name: "@wcpe/jm", version }
  const info = { ...manifest, filename: "wcpe-jm-1.2.3.tgz", integrity: "sha512-test", files: [] }
  for (const response of [[info], { [manifest.name]: info }]) {
    assert.equal(packReceipt(response, manifest), info)
  }
  for (const response of [
    null, [], [null], [info, info], {}, { other: info },
    { [manifest.name]: info, other: info }, { [manifest.name]: { ...info, name: "other" } },
    [{ ...info, version: "2.0.0" }], [{ ...info, filename: "../other.tgz" }],
    [{ ...info, files: null }], [{ ...info, integrity: "" }],
  ]) assert.throws(() => packReceipt(response, manifest), /打包回执/)
})

test("主包写入前复核已跳过的平台包，缺失或变更即停止", async () => {
  const packs = ["jm-linux-x64", "jm-linux-arm64", "jm"].map(name => ({
    name: "@wcpe/" + name, version, integrity: "sha512-" + name,
  }))
  for (const drift of [null, "different"]) {
    const remote = new Map([[packs[0].name, packs[0].integrity]])
    const sent = []
    await assert.rejects(publishAll(packs, async (pkg, full) => {
      assert.equal(full, true)
      return remote.get(pkg.name) ?? null
    }, async pkg => {
      sent.push(pkg.name)
      remote.set(pkg.name, pkg.integrity)
      remote.set(packs[0].name, drift)
    }), /平台包/)
    assert.deepEqual(sent, [packs[1].name])
  }
})
