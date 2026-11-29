# Food Truck API Go

Backend independiente en Go 1.27.4 con Fiber 3, PostgreSQL 18, pgx, sqlc, Goose, RustFS y Socket.IO. La API usa el prefijo `/api` y el puerto `8000` de forma predeterminada. Reutiliza los contenedores PostgreSQL y RustFS del directorio de infraestructura.

## Desarrollo local en PowerShell

Desde la raíz del sistema, enciende la infraestructura si está detenida.

```powershell
docker compose --project-directory food-truck-infrastructure/food-truck-db up -d
docker compose --project-directory food-truck-infrastructure/food-truck-rustfs up -d
Set-Location food-truck-api-go
go run ./cmd/api migrate
go run ./cmd/api migrate-status
go run ./cmd/api serve
```

El archivo `.env` local contiene la configuración de los servicios y queda excluido de Git y de la imagen. Para otro entorno, copia `.env.example` a `.env` y completa las credenciales. Los buckets `business` y `products` deben existir en RustFS. El AWS SDK for Go v2 usa `RUSTFS_ENDPOINT` para las operaciones S3. `RUSTFS_PUBLIC_ENDPOINT` determina el host de las URLs firmadas que abre el navegador.

Para cargar datos manualmente, abre `../seed-demo.sql` en DBeaver, apunta a `foodtruck` en PostgreSQL y ejecútalo después de las migraciones. Usa `go run ./cmd/api bootstrap-admin` con las variables `BOOTSTRAP_ADMIN_*` si vas a iniciar sin esa semilla. El comando es idempotente si ya existe un administrador activo.

## Docker local

Con PostgreSQL y RustFS iniciados, configura `DOCKER_DATABASE_URL` en `.env` con la misma base, usuario y contraseña de `DATABASE_URL` y cambia el host a `host.docker.internal`. Conserva `DATABASE_URL` con `localhost` para ejecutar Go directamente. Dentro de Docker, RustFS usa `DOCKER_RUSTFS_ENDPOINT`, cuyo valor predeterminado es `http://host.docker.internal:9000`. Para el navegador, `RUSTFS_PUBLIC_ENDPOINT` sigue apuntando a `http://localhost:9000`.

Desde esta carpeta:

```powershell
docker compose build
docker compose run --rm --no-deps api migrate
docker compose up -d
docker compose logs --tail 30 api
(Invoke-RestMethod http://localhost:8000/api/health).data.services.database
```

El cliente usa `http://localhost:8000/api` en desarrollo. Los namespaces son `/operations` y `/printer-worker` bajo `/socket.io/`. Para el agente, usa `PRINTER_API_URL=http://localhost:8000/api` y el token emitido al crear o rotar un agente desde la aplicación.

Usa `docker compose down` para retirar el contenedor de la API y su red local. PostgreSQL y RustFS se administran desde sus propios proyectos de Compose.

## Producción en Dokploy

1. Selecciona `compose.prod.yml` en un servicio de tipo **Docker Compose**. Deja **Isolated Deployments** desactivado para usar la red compartida `dokploy-network`. El servicio de la API se llama `food-truck` y escucha en el puerto interno `8000`. [Configuración de Docker Compose en Dokploy](https://docs.dokploy.com/docs/core/docker-compose)
2. Conecta PostgreSQL y RustFS a esa misma red. Usa el hostname interno de PostgreSQL en `DATABASE_URL`. En `RUSTFS_ENDPOINT`, usa el hostname interno del servicio S3, por ejemplo `http://food-truck-rustfs:9000` si le asignas ese alias. Crea los buckets configurados en RustFS.
3. Usa [`.env.prod.example`](.env.prod.example) como plantilla para **Environment**. Puedes completarla en una copia local llamada `.env.prod`, ignorada por Git, y pegar los valores en Dokploy. Dokploy los guarda en `.env` junto al Compose y `env_file` los pasa al contenedor. El `.env` de tu PC se usa para el desarrollo local. [Variables de Docker Compose en Dokploy](https://docs.dokploy.com/docs/core/docker-compose#environment)
4. Con un dominio HTTPS compartido, reenvía `/api/` y `/socket.io/` al servicio `food-truck:8000` conservando las rutas. Pon el mismo origen HTTPS en `CORS_ORIGINS` y `PUBLIC_TICKET_ORIGIN`, usa `VITE_API_URL=/api` y apunta los agentes a la URL HTTPS terminada en `/api`. La plantilla usa cookies seguras con `SameSite=Lax`. En el despliegue de RustFS, asigna el dominio HTTPS de `RUSTFS_PUBLIC_ENDPOINT` al servicio S3 en el puerto `9000`, conservando el hostname y la ruta al pasar por el proxy. [Dominios de Docker Compose en Dokploy](https://docs.dokploy.com/docs/core/docker-compose/domains)
5. Aplica las migraciones desde tu PC antes de arrancar la versión nueva. El contenedor de producción ejecuta `food-truck serve`. Tras el despliegue, consulta `https://app.example.com/api/health` y verifica `data.services.database` y `data.services.storage`. La comprobación de storage verifica los dos buckets configurados en RustFS. El estado del esquema se comprueba con `migrate-status`.

### Migraciones y seed desde PowerShell

Ejecuta los comandos desde `food-truck-api-go`, con el código de la versión que vas a desplegar. Usan Goose y las migraciones incluidas en el proyecto. La URL de esta sesión debe ser accesible desde tu PC. La URL de Dokploy puede usar el hostname interno de Docker.

Si PostgreSQL solo es accesible desde el VPS, usa el acceso privado disponible. Por ejemplo, si está publicado en el loopback del VPS, abre un túnel en otra terminal con `ssh -N -L 15432:127.0.0.1:5432 usuario@tu-vps` y usa `127.0.0.1:15432` en la URL de tu PC. Usa un respaldo previo al migrar una base de producción con datos.

En PowerShell 7, introduce una URL de la forma `postgresql://USUARIO:CONTRASEÑA@HOST:PUERTO/foodtruck?sslmode=require` si PostgreSQL ofrece TLS. Para un túnel SSH hacia un PostgreSQL sin TLS interno, usa `sslmode=disable` en la conexión local al túnel.

```powershell
$previousDatabase = $env:DATABASE_URL
$productionDatabase = Read-Host 'URL de PostgreSQL accesible desde tu PC' -MaskInput
if ([string]::IsNullOrWhiteSpace($productionDatabase)) { throw 'Falta la URL de PostgreSQL' }
try {
    $env:DATABASE_URL = $productionDatabase
    go run ./cmd/api migrate-status
    if ($LASTEXITCODE -ne 0) { throw 'Falló la consulta del estado de migraciones' }

    go run ./cmd/api migrate
    if ($LASTEXITCODE -ne 0) { throw 'Falló la migración' }

    go run ./cmd/api migrate-status
    if ($LASTEXITCODE -ne 0) { throw 'Falló la verificación de migraciones' }
} finally {
    $env:DATABASE_URL = $previousDatabase
    Remove-Variable productionDatabase
}
```

Si necesitas cargar un seed preparado para esa base, ejecuta `psql --dbname $env:DATABASE_URL --set ON_ERROR_STOP=1 --file 'C:\ruta\seed-produccion.sql'` dentro del mismo bloque `try`, después de verificar las migraciones. `../seed-demo.sql` contiene datos de demostración. Para crear solo el primer administrador, usa `go run ./cmd/api bootstrap-admin` con `BOOTSTRAP_ADMIN_*` en esa sesión.

### Generar secretos en PowerShell

```powershell
function New-FoodTruckSecret([int]$Bytes = 32) {
    $buffer = [byte[]]::new($Bytes)
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($buffer) } finally { $rng.Dispose() }
    [BitConverter]::ToString($buffer).Replace('-', '').ToLowerInvariant()
}

$jwtSecret = New-FoodTruckSecret 32       # JWT_SECRET
$rustfsAccess = New-FoodTruckSecret 10    # RUSTFS_ACCESS_KEY
$rustfsSecret = New-FoodTruckSecret 24    # RUSTFS_SECRET_KEY
$databasePassword = New-FoodTruckSecret 24
$bootstrapPassword = New-FoodTruckSecret 24
Set-Clipboard -Value $jwtSecret
```

Copia cada variable al campo correspondiente. Usa el mismo par de credenciales S3 en RustFS y en la API. `JWT_SECRET` firma los tokens de acceso que viajan en las cookies, y la API genera los tokens de renovación.

## Desarrollo

La [guía de arquitectura](../arquitectura%20go%20escalable.md) describe los repositorios y los contratos de autenticación REST y Socket.IO.

`sqlc generate` es el equivalente de `prisma generate` en este proyecto. Lee los archivos SQL locales y regenera `internal/postgres/sqlc` sin URL de base de datos. Ejecútalo al cambiar consultas o el esquema y sube los archivos generados con el código. La imagen compila esos archivos durante el build. [Generación de código con sqlc](https://docs.sqlc.dev/en/latest/howto/generate.html)

```powershell
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
sqlc generate
go test ./...
go vet ./...
```

`migrate-down` revierte la última migración aplicada. Revertir la migración inicial elimina las tablas de la aplicación.
