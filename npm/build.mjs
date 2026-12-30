// npm/build.mjs — assemble the @3th1nk/owl npm package tree from the release
// archives built by the release workflow. Usage:
//
//   node npm/build.mjs <dist-dir> <out-dir> <version>
//
// Emits <out-dir>/owl (main launcher package, manifest templated from
// npm/owl/package.json with the version and pinned optionalDependencies
// stamped in) and one <out-dir>/owl-<os>-<arch> binary package per platform.
// Archives keep the Go names (windows/amd64); npm names use the npm tuple
// (win32/x64).

import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import path from 'node:path';

const [distDir, outDir, version] = process.argv.slice(2);
if (!distDir || !outDir || !version || !/^\d+\.\d+\.\d+$/.test(version)) {
  console.error('usage: node npm/build.mjs <dist-dir> <out-dir> <version>');
  process.exit(1);
}

const PLATFORMS = [
  { npm: 'darwin-arm64', goos: 'darwin', goarch: 'arm64', ext: 'tar.gz' },
  { npm: 'darwin-x64', goos: 'darwin', goarch: 'amd64', ext: 'tar.gz' },
  { npm: 'linux-arm64', goos: 'linux', goarch: 'arm64', ext: 'tar.gz' },
  { npm: 'linux-x64', goos: 'linux', goarch: 'amd64', ext: 'tar.gz' },
  { npm: 'win32-x64', goos: 'windows', goarch: 'amd64', ext: 'zip' },
];

function run(cmd, args) {
  const r = spawnSync(cmd, args, { encoding: 'utf8' });
  if (r.status !== 0) {
    console.error(`npm/build: ${cmd} ${args.join(' ')} failed:\n${r.stderr}`);
    process.exit(1);
  }
}

function extract(archive, osName) {
  const dest = mkdtempSync(path.join(tmpdir(), 'owl-npm-'));
  if (osName === 'windows') {
    run('unzip', ['-q', archive, '-d', dest]);
  } else {
    run('tar', ['xzf', archive, '-C', dest]);
  }
  return dest;
}

function die(msg) {
  console.error(`npm/build: ${msg}`);
  process.exit(1);
}

rmSync(outDir, { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });

const repoRoot = path.resolve(new URL('..', import.meta.url).pathname);

for (const p of PLATFORMS) {
  const archive = path.join(distDir, `owl-v${version}-${p.goos}-${p.goarch}.${p.ext}`);
  if (!statSync(archive, { throwIfNoEntry: false })) {
    die(`missing release archive ${archive}`);
  }
  const tmp = extract(archive, p.goos);
  const binName = p.goos === 'windows' ? 'owl.exe' : 'owl';
  const src = path.join(tmp, `owl-v${version}-${p.goos}-${p.goarch}`, binName);
  const pkgDir = path.join(outDir, `owl-${p.npm}`);
  mkdirSync(path.join(pkgDir, 'bin'), { recursive: true });
  copyFileSync(src, path.join(pkgDir, 'bin', binName));
  chmodSync(path.join(pkgDir, 'bin', binName), 0o755);
  if (statSync(path.join(pkgDir, 'bin', binName)).size === 0) {
    die(`binary for ${p.npm} extracted empty from ${archive}`);
  }
  writeFileSync(path.join(pkgDir, 'package.json'), JSON.stringify({
    name: `@3th1nk/owl-${p.npm}`,
    version,
    description: `Prebuilt owl binary for ${p.npm}; install the main package @3th1nk/owl instead.`,
    license: 'Apache-2.0',
    repository: { type: 'git', url: 'https://github.com/3th1nk/owl.git' },
    os: [p.goos === 'windows' ? 'win32' : p.goos],
    cpu: [p.goarch === 'amd64' ? 'x64' : 'arm64'],
    files: ['bin', 'README.md'],
    publishConfig: { access: 'public', registry: 'https://registry.npmjs.org' },
  }, null, 2) + '\n');
  writeFileSync(path.join(pkgDir, 'README.md'),
    `# @3th1nk/owl-${p.npm}\n\nPrebuilt [owl](https://github.com/3th1nk/owl) binary for ${p.npm}. Do not install this package directly — install the main package \`@3th1nk/owl\`, which pulls in the matching platform package automatically.\n`);
}

// main package: template from npm/owl, stamp version + pinned platform deps
const mainDir = path.join(outDir, 'owl');
const templateDir = path.join(repoRoot, 'npm', 'owl');
if (!statSync(path.join(templateDir, 'bin', 'owl.js'), { throwIfNoEntry: false })) {
  die('missing npm/owl/bin/owl.js launcher');
}
mkdirSync(path.join(mainDir, 'bin'), { recursive: true });
copyFileSync(path.join(templateDir, 'bin', 'owl.js'), path.join(mainDir, 'bin', 'owl.js'));
chmodSync(path.join(mainDir, 'bin', 'owl.js'), 0o755);
copyFileSync(path.join(templateDir, 'README.md'), path.join(mainDir, 'README.md'));
const mainPkg = JSON.parse(readFileSync(path.join(templateDir, 'package.json'), 'utf8'));
mainPkg.version = version;
mainPkg.optionalDependencies = Object.fromEntries(
  PLATFORMS.map((p) => [`@3th1nk/owl-${p.npm}`, version]),
);
writeFileSync(path.join(mainDir, 'package.json'), JSON.stringify(mainPkg, null, 2) + '\n');

const names = readdirSync(outDir).sort().join(', ');
console.log(`npm/build: generated ${names} for ${version}`);
