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

## Docker Compose

Con la infraestructura iniciada, desde esta carpeta:

```powershell
docker compose build
docker compose run --rm --no-deps api migrate
docker compose up -d
docker compose logs -f api
```

Compose se une a las redes externas PostgreSQL y RustFS. `DOCKER_DATABASE_URL` usa el servicio `postgres` de esa red. Las variables `POSTGRES_DOCKER_NETWORK` y `RUSTFS_DOCKER_NETWORK` permiten apuntar a otras redes. En Dokploy, configura las URLs de red privada, el origen público de RustFS, CORS y el dominio del ticket. Ejecuta `migrate` con la misma imagen antes de iniciar el servicio web. Usa `NODE_ENV=production`, `AUTH_COOKIE_SECURE=true` y un `JWT_SECRET` propio. La aplicación y Socket.IO escuchan en el mismo puerto. El proxy debe reenviar el polling y el upgrade de WebSocket de `/socket.io/`. Incluye el origen del frontend en `CORS_ORIGINS` para ambos transportes.

El cliente usa `http://localhost:8000/api` en desarrollo. Los namespaces son `/operations` y `/printer-worker` bajo `/socket.io/`. Para el agente, usa `PRINTER_API_URL=http://localhost:8000/api` y el token emitido al crear o rotar un agente desde la aplicación.

Para detener la API al acabar una prueba, usa `docker compose stop api`. Desde esta carpeta, puedes detener PostgreSQL con `docker compose --project-directory ../food-truck-infrastructure/food-truck-db stop postgres`. Los contenedores se pueden volver a iniciar sin perder el esquema ni los datos que hayas cargado.

## Desarrollo

La [guía de arquitectura](../arquitectura%20go%20escalable.md) describe los repositorios y los contratos de autenticación REST y Socket.IO.

```powershell
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
sqlc generate
go test ./...
go vet ./...
```

`migrate-down` revierte la última migración aplicada. Revertir la migración inicial elimina las tablas de la aplicación.
