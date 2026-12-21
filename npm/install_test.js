#!/usr/bin/env node

const assert = require("assert");
const { execFileSync, spawnSync } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const {
  archiveNameForTarget,
  archiveURLForTarget,
  binaryNameForPlatform,
  checksumForArchive,
  createWindowsBpShim,
  defaultDownloadBaseURL,
  downloadErrorMessage,
  extractWindowsArchive,
  normalizeBaseURL,
  parseChecksum,
  sha256,
  targetForPlatform,
  verifyArchiveChecksum,
  version,
  windowsArchiveEnv,
} = require("./install");
const pkg = require("./package.json");

const packagedBp = fs.readFileSync(path.join(__dirname, "bin", "bp"), "utf8");
assert.ok(packagedBp.startsWith("#!/usr/bin/env node"));

function withTempDir(fn) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "bp-npm-test-"));
  try {
    fn(dir);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

assert.strictEqual(pkg.bin.bp, "bin/bp");
assert.strictEqual(pkg.name, "@byteplus/cli");
assert.strictEqual(version, pkg.version);
assert.strictEqual(pkg.repository.url, "https://github.com/byteplus-sdk/byteplus-cli");
assert.strictEqual(defaultDownloadBaseURL, "https://cloudcache.volccdn.com/bp");
assert.strictEqual(binaryNameForPlatform("win32"), "bp.exe");
assert.strictEqual(binaryNameForPlatform("linux"), "bp");
assert.strictEqual(binaryNameForPlatform("darwin"), "bp");
assert.strictEqual(normalizeBaseURL("https://example.com/base///"), "https://example.com/base");
assert.deepStrictEqual(targetForPlatform("darwin", "arm64"), {
  platform: "darwin",
  arch: "arm64",
});
assert.deepStrictEqual(targetForPlatform("linux", "arm"), {
  platform: "linux",
  arch: "arm",
});
assert.deepStrictEqual(targetForPlatform("win32", "arm64"), {
  platform: "windows",
  arch: "arm64",
});
assert.strictEqual(targetForPlatform("win32", "arm"), null);
assert.strictEqual(
  archiveNameForTarget({ platform: "darwin", arch: "arm64" }, "1.2.3"),
  "byteplus-cli_1.2.3_darwin_arm64.zip"
);
assert.strictEqual(
  archiveURLForTarget(
    { platform: "linux", arch: "amd64" },
    "1.2.3",
    "https://bucket.example.com/releases///"
  ),
  "https://bucket.example.com/releases/v1.2.3/byteplus-cli_1.2.3_linux_amd64.zip"
);
assert.match(
  downloadErrorMessage(404, "https://example.com/missing.zip"),
  /\nPlease download BytePlus CLI from the official releases page: https:\/\/github\.com\/byteplus-sdk\/byteplus-cli\/releases/
);

const checksumContent = `
696221f4d866a9f194806057b234a9d1609aeaec347b4a6b315cbaa8592640eb  byteplus-cli_1.0.13_darwin_amd64.zip
fe04ac6269206520c97197601e8174917e66eaea34ddafdbd1565e81de62e54a  ./byteplus-cli_1.0.13_darwin_arm64.zip
`;
const checksumEntries = parseChecksum(checksumContent);
assert.strictEqual(checksumEntries.length, 2);
assert.deepStrictEqual(checksumEntries[0], {
  hash: "696221f4d866a9f194806057b234a9d1609aeaec347b4a6b315cbaa8592640eb",
  filename: "byteplus-cli_1.0.13_darwin_amd64.zip",
});
assert.strictEqual(
  checksumForArchive(checksumContent, "byteplus-cli_1.0.13_darwin_amd64.zip"),
  "696221f4d866a9f194806057b234a9d1609aeaec347b4a6b315cbaa8592640eb"
);
assert.strictEqual(
  checksumForArchive(checksumContent, "byteplus-cli_1.0.13_darwin_arm64.zip"),
  "fe04ac6269206520c97197601e8174917e66eaea34ddafdbd1565e81de62e54a"
);
assert.throws(
  () => parseChecksum("not-a-checksum  byteplus-cli_1.0.13_linux_amd64.zip"),
  /Invalid checksum line 1/
);
assert.throws(
  () => checksumForArchive(checksumContent, "byteplus-cli_1.0.13_linux_amd64.zip"),
  /Checksum entry not found/
);
assert.strictEqual(
  sha256(Buffer.from("abc")),
  "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
);

withTempDir((dir) => {
  const checksumPath = path.join(dir, "checksum");
  const archiveData = Buffer.from("archive-data");
  const archiveName = "byteplus-cli_1.2.3_linux_amd64.zip";
  const expected = sha256(archiveData);

  fs.writeFileSync(checksumPath, `${expected}  ${archiveName}\n`);
  assert.strictEqual(verifyArchiveChecksum(archiveData, archiveName, checksumPath), expected);

  fs.writeFileSync(checksumPath, `${"0".repeat(64)}  ${archiveName}\n`);
  assert.throws(
    () => verifyArchiveChecksum(archiveData, archiveName, checksumPath),
    /official releases page: https:\/\/github\.com\/byteplus-sdk\/byteplus-cli\/releases/
  );
});

const parentEnv = { psMODULEpath: "pwsh7-modules", Path: "tools" };
assert.deepStrictEqual(windowsArchiveEnv(parentEnv, "release.zip", "target"), {
  Path: "tools",
  BYTEPLUS_CLI_INSTALL_ZIP: "release.zip",
  BYTEPLUS_CLI_INSTALL_DEST: "target",
});
assert.strictEqual(parentEnv.psMODULEpath, "pwsh7-modules");

if (process.platform === "win32") {
  withTempDir((dir) => {
    const destination = path.join(dir, "O'Brien [预览]");
    fs.mkdirSync(destination);

    // ZIP 仅含 bp.exe，内容为 ok，测试解压时无需联网或运行其中的文件。
    const zipPath = path.join(destination, "release [amd64].zip");
    const zip = Buffer.from(
      "UEsDBBQAAAAAAAAAIVxH3dx5AgAAAAIAAAAGAAAAYnAuZXhlb2tQSwECFAAUAAAAAAAAACFcR93c" +
        "eQIAAAACAAAABgAAAAAAAAAAAAAAAAAAAAAAYnAuZXhlUEsFBgAAAAABAAEANAAAACYAAAAAAA==",
      "base64"
    );
    fs.writeFileSync(zipPath, zip);

    // 精简 PATH 的终端仍应通过系统目录启动 Windows PowerShell。
    const system32 = path.join(process.env.SystemRoot, "System32");
    extractWindowsArchive(zipPath, destination, (command, args, options) => {
      assert.ok(path.isAbsolute(command));
      for (const name of Object.keys(options.env)) {
        if (name.toLowerCase() === "path") {
          options.env[name] = system32;
        }
      }
      return execFileSync(command, args, options);
    });
    assert.strictEqual(fs.readFileSync(path.join(destination, "bp.exe"), "utf8"), "ok");

    fs.writeFileSync(zipPath, "not a zip");
    assert.throws(
      () => extractWindowsArchive(zipPath, destination),
      (error) => {
        assert.ok(error.status > 0);
        const diagnostic = error.stderr.toString().trim();
        return diagnostic.length > 0 && error.message.includes(diagnostic);
      }
    );

    // 同一目录内重试应覆盖旧文件，支持 npm rebuild 等重装流程。
    fs.writeFileSync(path.join(destination, "bp.exe"), "old");
    fs.writeFileSync(zipPath, zip);

    // 模拟 5.1 启动后优先搜索用户安装的同名模块，避免修改机器的模块目录。
    const userModule = path.join(dir, "Microsoft.PowerShell.Archive");
    fs.mkdirSync(userModule);
    fs.writeFileSync(
      path.join(userModule, "Microsoft.PowerShell.Archive.psm1"),
      "function Expand-Archive { throw 'Unexpected user Archive module' }"
    );
    extractWindowsArchive(zipPath, destination, (command, args, options) => {
      const systemModules = path.join(system32, "WindowsPowerShell", "v1.0", "Modules");
      options.env.PSModulePath = [dir, systemModules].join(path.delimiter);
      return execFileSync(command, args, options);
    });
    assert.strictEqual(fs.readFileSync(path.join(destination, "bp.exe"), "utf8"), "ok");
  });
}

withTempDir((dir) => {
  const binDir = path.join(dir, "bin");
  fs.mkdirSync(binDir, { recursive: true });

  const exePath = path.join(binDir, "bp.exe");
  fs.writeFileSync(exePath, "#!/bin/sh\necho bp.exe \"$@\"\nexit 7\n");
  fs.chmodSync(exePath, 0o755);

  createWindowsBpShim(binDir);

  const shimPath = path.join(binDir, "bp");
  assert.ok(fs.existsSync(shimPath), "Windows npm entry bin/bp should exist");

  if (process.platform === "win32") {
    const shim = fs.readFileSync(shimPath, "utf8");
    assert.ok(shim.includes('path.join(__dirname, "bp.exe")'));
  } else {
    const result = spawnSync(process.execPath, [shimPath, "arg1", "arg2"], {
      encoding: "utf8",
    });
    assert.strictEqual(result.status, 7);
    assert.strictEqual(result.stdout.trim(), "bp.exe arg1 arg2");
  }
});

console.log("install tests passed");
