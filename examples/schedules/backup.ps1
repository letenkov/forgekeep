# Run from Task Scheduler under a dedicated user with private archive storage.
$ErrorActionPreference = 'Stop'
$root = Join-Path $HOME 'Forgekeep'
$bin = Join-Path $root 'forgekeep.exe'
$config = Join-Path $root 'profiles.json'
$vault = Join-Path $root 'vault'
$plan = Join-Path $root ("plan-{0}.json" -f [Guid]::NewGuid())
& $bin plan --config $config --out $plan
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$run = & $bin backup --plan $plan --vault $vault
if ($LASTEXITCODE -ne 0) { throw "Backup failed. $run" }
& $bin verify $run
exit $LASTEXITCODE
