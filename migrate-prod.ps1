#Requires -Version 7.2

$previousDatabase = $env:DATABASE_URL
$productionDatabase = Read-Host 'URL de PostgreSQL de producción' -MaskInput
if ([string]::IsNullOrWhiteSpace($productionDatabase)) {
    throw 'Falta la URL de PostgreSQL'
}

try {
    $env:DATABASE_URL = $productionDatabase

    go -C $PSScriptRoot run ./cmd/api migrate-status
    if ($LASTEXITCODE -ne 0) { throw 'Falló la consulta de estado de migraciones' }

    go -C $PSScriptRoot run ./cmd/api migrate
    if ($LASTEXITCODE -ne 0) { throw 'Falló la migración' }

    go -C $PSScriptRoot run ./cmd/api migrate-status
    if ($LASTEXITCODE -ne 0) { throw 'Falló la verificación de migraciones' }
} finally {
    $env:DATABASE_URL = $previousDatabase
    Remove-Variable productionDatabase
}
