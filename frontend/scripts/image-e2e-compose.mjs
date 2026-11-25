// Real isolated F5: Compose services, Vite, and configuration through a browser.
// Does not read the developer .env or seed the channel/route/key under test.
import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdir, open, readFile, writeFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const frontend = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const root = resolve(frontend, '..')
const project = `media2api-f5-${Date.now()}-${randomBytes(3).toString('hex')}`
const directory = join(root, 'output', project)
const distro = process.env.MEDIA2API_F5_WSL_DISTRO
const keep = process.env.MEDIA2API_F5_KEEP_COMPOSE === '1'
const skipBuild = process.env.MEDIA2API_F5_SKIP_BUILD === '1'
const requestedImageTag = process.env.MEDIA2API_F5_IMAGE_TAG
const host = distro ? 'localhost' : '127.0.0.1'
let stage = 'prerequisites'
let composeStarted = false
let vite
let log
let composeArgs
let dockerEndpoint
let logWrites = Promise.resolve()
const interrupt = new AbortController()
const children = new Set()
const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) =>
  !/^(MEDIA2API_|OBJECT_STORE_|POSTGRES_|REDIS_|MINIO_|ACCEPTANCE_|OPERATOR_|SCHEDULER_|FAKE_PROVIDER_|DATABASE_URL$|REDIS_URL$|COMPOSE_|DOCKER_HOST$|DOCKER_CONTEXT$|DOCKER_TLS_VERIFY$|DOCKER_CERT_PATH$)/i.test(key)))

function writeLog(bytes) {
  if (log) logWrites = logWrites.then(() => log.write(bytes)).catch(() => { process.exitCode ||= 1 })
}
const delay = milliseconds => new Promise(resolveDelay => setTimeout(resolveDelay, milliseconds))
function control(file, args) {
  return new Promise(resolveControl => {
    const child = spawn(file, args, { env: cleanEnv, windowsHide: true, stdio: 'ignore' })
    const timer = setTimeout(() => { child.kill('SIGKILL'); resolveControl(false) }, 8000)
    child.once('error', () => { clearTimeout(timer); resolveControl(false) })
    child.once('close', code => { clearTimeout(timer); resolveControl(code === 0) })
  })
}
function track(child, remote) {
  const entry = { child, remote, exited: false, stopping: null }
  entry.closed = new Promise(resolveClosed => {
    const finish = () => { entry.exited = true; children.delete(entry); resolveClosed() }
    child.once('close', finish)
    child.once('error', finish)
  })
  children.add(entry)
  return entry
}
async function stopChild(entry) {
  if (entry.stopping) return entry.stopping
  entry.stopping = (async () => {
    if (entry.remote) {
      // Each WSL command runs in its own Linux process group. The marker guards
      // against PID reuse; never stop a distro, daemon, or unrelated command.
      const { pidFile, marker } = entry.remote
      const pid = (await readFile(pidFile, 'utf8').catch(() => '')).trim()
      if (/^[1-9][0-9]*$/.test(pid)) await control('wsl.exe', ['-d', distro, '--', 'sudo', '-n', '/bin/sh',
        composePath(join(frontend, 'scripts/image-e2e-wsl.sh')), 'stop', pid, marker])
    }
    const pid = entry.child.pid
    if (!entry.exited && pid) {
      if (process.platform === 'win32') await control('taskkill.exe', ['/PID', String(pid), '/T', '/F'])
      else {
        try { process.kill(-pid, 'SIGTERM') } catch { /* already exited */ }
        await Promise.race([entry.closed, delay(3000)])
        try { process.kill(-pid, 'SIGKILL') } catch { /* group already exited */ }
      }
      await Promise.race([entry.closed, delay(3000)])
      if (!entry.exited) entry.child.kill('SIGKILL')
    }
    entry.child.stdout?.destroy()
    entry.child.stderr?.destroy()
  })()
  return entry.stopping
}
function run(file, args, { env = cleanEnv, capture = false, timeout = 900_000, cleanup = false, remote } = {}) {
  if (interrupt.signal.aborted && !cleanup) return Promise.reject(new Error('Fixture interrupted'))
  return new Promise((resolveRun, reject) => {
    const child = spawn(file, args, { cwd: root, env, windowsHide: true, detached: process.platform !== 'win32', stdio: ['ignore', 'pipe', 'pipe'] })
    const entry = track(child, remote)
    let output = ''
    let stopping = false
    const abort = () => {
      if (stopping) return
      stopping = true
      clearTimeout(timer)
      interrupt.signal.removeEventListener('abort', abort)
      void stopChild(entry).finally(() => reject(new Error('Command stopped; see private fixture log')))
    }
    const timer = setTimeout(abort, timeout)
    if (!cleanup) interrupt.signal.addEventListener('abort', abort, { once: true })
    child.stdout.on('data', bytes => { if (capture) output += bytes; else writeLog(bytes) })
    child.stderr.on('data', writeLog)
    const release = () => { clearTimeout(timer); interrupt.signal.removeEventListener('abort', abort) }
    child.on('error', error => { release(); reject(error) })
    child.on('close', code => {
      release()
      if (stopping) return
      if (code === 0) resolveRun(output)
      else reject(new Error('Command failed; see private fixture log'))
    })
  })
}
function docker(args, options) {
  const proxy = process.env.MEDIA2API_F5_WSL_PROXY
  const wslEnvironment = proxy ? ['env', `HTTP_PROXY=${proxy}`, `HTTPS_PROXY=${proxy}`, 'NO_PROXY=localhost,127.0.0.1,::1'] : []
  if (!distro) return run('docker', ['--host', dockerEndpoint, ...args], options)
  const marker = `${project}-${randomBytes(8).toString('hex')}`
  const pidFile = join(directory, `${marker}.pid`)
  return run('wsl.exe', ['-d', distro, '--', 'sudo', '-n', 'env', `MEDIA2API_F5_CHILD_MARKER=${marker}`,
    ...wslEnvironment, '/usr/bin/setsid', '--wait', '/bin/sh', composePath(join(frontend, 'scripts/image-e2e-wsl.sh')),
    'start', composePath(pidFile), '/usr/bin/docker', '--host', 'unix:///var/run/docker.sock', ...args],
  { ...options, remote: { pidFile, marker } })
}
const compose = (args, options) => docker([...composeArgs, ...args], options)
const composePath = path => distro ? `/mnt/${path[0].toLowerCase()}${path.slice(2).replaceAll('\\', '/')}` : path
async function port() {
  return new Promise((resolvePort, reject) => {
    const server = createServer()
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      const value = server.address().port
      server.close(error => error ? reject(error) : resolvePort(value))
    })
  })
}
async function ready(url, seconds = 120) {
  const deadline = Date.now() + seconds * 1000
  while (Date.now() < deadline) {
    interrupt.signal.throwIfAborted()
    try { if ((await fetch(url, { signal: AbortSignal.timeout(3000), redirect: 'error' })).ok) return } catch { /* startup */ }
    await new Promise(resolveWait => setTimeout(resolveWait, 1000))
  }
  throw new Error('Service did not become ready')
}

function onSignal(signal) {
  process.exitCode = signal === 'SIGINT' ? 130 : 143
  interrupt.abort()
  if (vite && !vite.exited) void stopChild(vite)
}
process.on('SIGINT', onSignal)
process.on('SIGTERM', onSignal)

async function privateDirectory() {
  await mkdir(join(root, 'output'), { recursive: true })
  await mkdir(directory, { mode: 0o700 })
  if (process.platform !== 'win32') return
  const identity = await run('whoami.exe', ['/user', '/fo', 'csv', '/nh'], { capture: true, timeout: 10_000 })
  const sid = identity.match(/S-1-5-[0-9-]+/)?.[0]
  if (!sid) throw new Error('Cannot resolve current Windows identity')
  // Apply ACLs while the directory is empty. Children inherit only these ACEs;
  // POSIX mode bits do not make Windows files private.
  await run('icacls.exe', [directory, '/inheritance:r', '/grant:r', `*${sid}:(OI)(CI)F`,
    '*S-1-5-18:(OI)(CI)F', '*S-1-5-32-544:(OI)(CI)F'], { capture: true, timeout: 10_000 })
}

async function localDockerEndpoint() {
  if (distro) return 'unix:///var/run/docker.sock'
  const result = await run('docker', ['context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'], { capture: true, timeout: 10_000 })
  const endpoint = result.trim()
  if (!/^unix:\/\/\//.test(endpoint) && !/^npipe:\/\/\/\/\.\/pipe\/[a-zA-Z0-9_.-]+$/.test(endpoint)) {
    throw new Error('F5 requires a local Docker unix socket or Windows named pipe')
  }
  return endpoint
}

try {
  if (distro && process.platform !== 'win32') throw new Error('WSL option requires Windows')
  stage = 'image-tag-validation'
  if (skipBuild && !requestedImageTag) throw new Error('Skipping build requires MEDIA2API_F5_IMAGE_TAG')
  if (requestedImageTag && !/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/.test(requestedImageTag)) throw new Error('Invalid image tag')
  stage = 'private-runtime-directory'
  await privateDirectory()
  log = await open(join(directory, 'fixture.log'), 'a', 0o600)
  stage = 'docker-prerequisites'
  dockerEndpoint = await localDockerEndpoint()
  await docker(['info', '--format', '{{.ServerVersion}}'])
  await docker(['compose', 'version'])
  if (skipBuild) {
    stage = 'existing-image-validation'
    await docker(['image', 'inspect', `media2api:${requestedImageTag}`, `media2api-fake-provider:${requestedImageTag}`], { capture: true })
  }
  const ports = []
  while (ports.length < 4) { const candidate = await port(); if (!ports.includes(candidate)) ports.push(candidate) }
  const [apiPort, providerPort, minioPort, frontendPort] = ports
  const origin = value => `http://${host}:${value}`
  const operatorToken = randomBytes(32).toString('hex')
  const environment = {
    ACCEPTANCE_API_PORT: apiPort, FAKE_PROVIDER_PORT: providerPort,
    MINIO_API_PORT: minioPort, POSTGRES_DB: 'media2api_f5', POSTGRES_USER: 'media2api',
    POSTGRES_PASSWORD: randomBytes(24).toString('hex'),
    MINIO_ROOT_USER: 'media2api', MINIO_ROOT_PASSWORD: randomBytes(24).toString('hex'),
    MEDIA2API_OPERATOR_TOKEN: operatorToken,
    MEDIA2API_PROVIDER_MASTER_KEY: randomBytes(32).toString('base64'),
    MEDIA2API_CLIENT_KEY_PEPPER: randomBytes(32).toString('base64'),
    MEDIA2API_IMAGE_TAG: requestedImageTag || project,
    MEDIA2API_FAKE_PROVIDER_PROCESSING_POLLS: 10,
    MEDIA2API_DATABASE_MAX_CONNS: 8, MEDIA2API_DATABASE_MIN_CONNS: 1,
    OBJECT_STORE_PUBLIC_ENDPOINT: origin(minioPort), MEDIA2API_OBJECT_STORE_DRIVER: 's3',
    OBJECT_STORE_ENDPOINT: 'http://minio:9000', OBJECT_STORE_BUCKET: 'media2api-f5',
  }
  const envFile = join(directory, 'compose.env')
  await writeFile(envFile, Object.entries(environment).map(([key, value]) => `${key}=${value}\n`).join(''), { mode: 0o600 })
  const overrideFile = join(directory, 'compose.f5.yaml')
  const publishedPorts = { api: [apiPort, 8080], 'fake-provider': [providerPort, 8090], minio: [minioPort, 9000] }
  const override = ['services:', ...Object.entries(publishedPorts).map(([service, [published, target]]) =>
    `  ${service}:\n    ports: !override\n      - "127.0.0.1:${published}:${target}"`),
  '  postgres:\n    ports: !override []', '  redis:\n    ports: !override []',
  ].join('\n')
  await writeFile(overrideFile, `${override}\n`, { mode: 0o600 })
  composeArgs = ['compose', '--env-file', composePath(envFile), '-f', composePath(join(root, 'compose.yaml')),
    '-f', composePath(overrideFile), '--profile', 'acceptance', '--profile', 'minio', '-p', project]
  // Check the fully merged configuration before starting any containers.
  const configuration = JSON.parse(await compose(['config', '--format', 'json'], { capture: true }))
  for (const [name, service] of Object.entries(configuration.services)) {
    const bindings = service.ports ?? []
    if (bindings.some(binding => binding.host_ip !== '127.0.0.1')) throw new Error('Non-loopback fixture port')
    if (['postgres', 'redis'].includes(name) && bindings.length) throw new Error('Unexpected database fixture port')
    if (name === 'minio' && (bindings.length !== 1 || bindings[0].target !== 9000)) throw new Error('Unexpected MinIO fixture port')
  }
  console.log(`Isolated fixture: ${project}\nPrivate runtime and evidence: ${directory}`)
  stage = 'compose-build'
  if (!skipBuild) await compose(['build', '--pull=false',
    ...(process.env.MEDIA2API_F5_WSL_PROXY ? ['--build-arg', `HTTP_PROXY=${process.env.MEDIA2API_F5_WSL_PROXY}`,
      '--build-arg', `HTTPS_PROXY=${process.env.MEDIA2API_F5_WSL_PROXY}`] : []), 'api', 'fake-provider'])
  stage = 'compose-up'
  composeStarted = true
  await compose(['up', '-d', '--wait', 'minio'])
  await compose(['run', '--rm', '--no-deps', 'minio-init'])
  await compose(['up', '-d', '--no-build', 'api', 'fake-provider'])
  stage = 'service-health'
  await Promise.all([
    ready(`${origin(apiPort)}/health/ready`),
    ready(`${origin(providerPort)}/health`), ready(`${origin(minioPort)}/minio/health/live`),
  ])
  stage = 'bootstrap-foundation'
  const bootstrap = JSON.parse(await compose(['run', '--rm', '--no-deps', 'api', 'bootstrap',
    '--profile', 'frontend-f5', '--tenant-name', 'Frontend F5 Acceptance'], { capture: true }))
  // Bootstrap creates access only. The browser creates its own model and routes.
  const runtimeFile = join(directory, 'runtime.json')
  const runtime = {
    compose_project: project, postgres_database: 'media2api_f5', tenant_id: bootstrap.tenant_id,
    operator_token: operatorToken, operator_url: origin(apiPort), api_url: origin(apiPort),
    frontend_url: `http://127.0.0.1:${frontendPort}`, fake_provider_url: origin(providerPort),
    object_store_url: origin(minioPort), upstream_base_url: 'http://fake-provider:8090/v1',
    docker_endpoint: dockerEndpoint, wsl_distro: distro ?? null,
    compose_files: [join(root, 'compose.yaml'), overrideFile], compose_env_file: envFile,
  }
  await writeFile(runtimeFile, `${JSON.stringify(runtime, null, 2)}\n`, { mode: 0o600 })
  stage = 'vite-start'
  vite = spawn(process.execPath, [join(frontend, 'node_modules/vite/bin/vite.js'), '--host', '127.0.0.1', '--port', String(frontendPort)],
    { cwd: frontend, windowsHide: true, detached: process.platform !== 'win32', stdio: ['ignore', log.fd, log.fd], env: { ...cleanEnv,
      MEDIA2API_OPERATOR_PROXY_TARGET: runtime.operator_url, MEDIA2API_API_PROXY_TARGET: runtime.api_url } })
  vite = track(vite)
  runtime.vite_pid = vite.child.pid
  await writeFile(runtimeFile, `${JSON.stringify(runtime, null, 2)}\n`, { mode: 0o600 })
  await ready(runtime.frontend_url, 45)
  if (vite.exited) throw new Error('Vite exited before acceptance')
  stage = 'browser-acceptance'
  const result = await run(process.execPath, [join(frontend, 'scripts/verify-image-e2e.mjs')], { env: { ...cleanEnv,
    MEDIA2API_F5_RUNTIME_FILE: runtimeFile, MEDIA2API_F5_ALLOW_WRITES: 'isolated-fixture' }, capture: true, timeout: 600_000 })
  console.log(result.trim())
  await writeFile(join(directory, 'result.json'), result, { mode: 0o600 })
  stage = 'passed'
} catch {
  console.error(JSON.stringify({ passed: false, stage, directory }))
  process.exitCode ||= 1
} finally {
  // No application child may still write while Compose is torn down. KEEP
  // intentionally retains Vite on normal completion, but never on interruption.
  const keepVite = keep && !interrupt.signal.aborted && vite && !vite.exited
  await Promise.allSettled([...children].filter(entry => entry !== vite || !keepVite).map(stopChild))
  if (composeStarted) {
    await compose(['ps'], { cleanup: true, timeout: 15_000 }).catch(() => {})
    await compose(['logs', '--no-color'], { cleanup: true, timeout: 30_000 }).catch(() => {})
    if (!keep) await compose(['down', '--volumes', '--remove-orphans'], { cleanup: true, timeout: 90_000 }).catch(() => {
      process.exitCode ||= 1
      console.error(JSON.stringify({ passed: false, stage: 'compose-cleanup', directory, compose_project: project }))
    })
    else console.log(`Kept isolated project ${project}; private compose.env and runtime.json are in ${directory}`)
  }
  if (keepVite) vite.child.unref()
  await logWrites
  await log?.close()
  process.removeListener('SIGINT', onSignal)
  process.removeListener('SIGTERM', onSignal)
}
