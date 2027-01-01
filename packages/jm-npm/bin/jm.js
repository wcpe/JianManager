#!/usr/bin/env node
"use strict"

// 两个主包共享入口。只执行 npm 已安装的同版本平台分包，绝不回退到 PATH 中的同名程序。
const { spawn } = require("node:child_process")
const { readFileSync, statSync } = require("node:fs")
const path = require("node:path")
const manifest = require("../package.json")

function main() {
  const tool = manifest.name.slice("@wcpe/".length)
  const id = process.platform + "-" + process.arch
  const name = manifest.name + "-" + id
  const expected = manifest.optionalDependencies[name]
  const ext = process.platform === "win32" ? ".exe" : ""
  let binary
  try {
    if (!expected) throw new Error("不支持当前平台 " + id)
    const file = require.resolve(name + "/package.json")
    const platform = JSON.parse(readFileSync(file, "utf8"))
    if (platform.name !== name || platform.version !== manifest.version || expected !== manifest.version) {
      throw new Error("平台包和主包版本不一致")
    }
    binary = path.join(path.dirname(file), "bin", tool + ext)
    if (!statSync(binary).isFile()) throw new Error("制品不是普通文件")
  } catch {
    const release = tool + "-" + id.replace("win32", "windows").replace("x64", "amd64") + ext
    const reason = expected
      ? "缺少匹配的 " + name + "，请启用可选依赖并重装：npm install -g --include=optional " +
        manifest.name + "@" + manifest.version + "。也可从 GitHub Releases 下载 " + release
      : "该版本不支持 " + id + "，请查看 " + manifest.name + " 的平台列表"
    process.stderr.write(tool + ": " + reason + "\n")
    process.exitCode = 1
    return
  }

  const child = spawn(binary, process.argv.slice(2), {
    stdio: "inherit",
    env: { ...process.env, JIANMANAGER_CLI_SOURCE: "npm" },
  })
  let stopping = false
  const forward = signal => {
    stopping = true
    if (child.exitCode === null && child.signalCode === null) child.kill(signal)
  }
  for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) process.once(signal, () => forward(signal))
  child.on("error", err => {
    process.stderr.write(tool + ": 启动平台程序失败，" + err.message + "\n")
    process.exitCode = 1
  })
  child.on("exit", (code, signal) => {
    for (const name of ["SIGINT", "SIGTERM", "SIGHUP"]) process.removeAllListeners(name)
    if (signal !== null) process.kill(process.pid, signal)
    else process.exitCode = code ?? (stopping ? 143 : 1)
  })
}

main()
