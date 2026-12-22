# Guía de releases FOSS / F-Droid — Toka

Esta guía documenta cómo se construyen, verifican y distribuyen los APKs de Toka
a través de canales compatibles con usuarios FOSS (GitHub Releases, Obtainium y
F-Droid privado), así como qué falta para una eventual publicación en el
repositorio público oficial de F-Droid.

## Canales de distribución vigentes

| Canal | Fuente | Actualización |
|-------|--------|---------------|
| GitHub Releases | `.github/workflows/release.yml` (tags `vX.Y.Z`) | Manual o con [Obtainium](https://github.com/ImranR98/Obtainium) apuntando a `https://github.com/alonsoburon/toka` |
| F-Droid privado ("Nuxapower Apps") | `scripts/publicar-apk.sh` (`~/code/nuxapower-apps`) | Cliente F-Droid con el repo privado configurado |

**Regla de consistencia:** ambos canales deben servir **el mismo APK** (misma
firma y mismo `versionCode`) para que Android permita actualizar entre ellos sin
desinstalar ni perder datos locales.

## Compatibilidad con el repositorio público de F-Droid

Actualmente Toka **no cumple** todos los requisitos para entrar al repositorio
público oficial de F-Droid por dos motivos concretos:

1. **Dependencias propietarias de Google Play Services / Firebase** en
   `android/app/build.gradle.kts`:
   - `com.google.firebase:firebase-auth`
   - `com.google.firebase:firebase-firestore`
   - `androidx.credentials:credentials-play-services-auth`
   - `com.google.android.libraries.identity.googleid:googleid`
   - Plugin `com.google.gms.google-services` (requiere `android/app/google-services.json`, gitignoreado).
2. **Archivo `LICENSE` ausente** en la raíz del repositorio. Antes de publicar
   como FOSS o enviar metadata a un catálogo externo, se debe elegir y agregar
   un archivo `LICENSE` explícito (por ejemplo, GPL-3.0, Apache-2.0 o MIT).

Mientras la arquitectura vigente dependa de Firebase Auth + Firestore, el canal
F-Droid recomendado es el repositorio privado "Nuxapower Apps" y/o Obtainium.
Si en el futuro se retoma un flavor libre de GMS (por ejemplo, contra un backend
autoalojado), ese flavor podrá postularse al índice público de F-Droid con su
propia metadata Fastlane (`fastlane/metadata/android/`).

## Esquema de versiones

El workflow de release deriva ambos valores del tag `vX.Y.Z` (sin sufijos):

- `versionName`: `X.Y.Z` (ej. `0.3.0`)
- `versionCode`: `major * 10000 + minor * 100 + patch` (ej. `0.3.0` → `300`, `1.2.3` → `10203`)

Los valores se pasan a Gradle como `-PtokaVersionName` y `-PtokaVersionCode`.
Sin esas propiedades (builds locales de desarrollo), `android/app/build.gradle.kts`
usa el fallback `0.1.0-dev` / `versionCode = 1`.

**Importante:** no publiques en F-Droid un APK compilado con el fallback
`versionCode = 1`, porque los clientes lo considerarán más antiguo que
cualquier release anterior.

## Secrets requeridos en GitHub Actions

El workflow `.github/workflows/release.yml` exige estos cinco secrets (nunca se
versionan en el repo) y falla explícitamente si falta alguno:

| Secret | Uso |
|--------|-----|
| `ANDROID_KEYSTORE_BASE64` | Keystore de firma de release (`release.jks`) en base64 |
| `ANDROID_KEYSTORE_PASSWORD` | Contraseña del keystore |
| `ANDROID_KEY_ALIAS` | Alias de la llave de firma |
| `ANDROID_KEY_PASSWORD` | Contraseña de la llave |
| `GOOGLE_SERVICES_JSON_BASE64` | `android/app/google-services.json` real de Firebase (`com.toka.app`) en base64 |

El workflow de CI (`.github/workflows/ci.yml`) **no necesita secrets**: el job
de Android usa `android/app/src/debug/google-services.json` (solo para emulador
y build `com.toka.app.dev`).

## Artefactos publicados por release

Cada ejecución de `.github/workflows/release.yml` genera y adjunta al GitHub
Release:

- `toka-<X.Y.Z>.apk` — APK de release firmado y verificado con `apksigner verify --verbose --print-certs`.
- `toka-<X.Y.Z>.apk.sha256` — checksum SHA-256 para verificación de integridad.

La huella SHA-1 del certificado de release registrada en Firebase (`toka-hogar-037f`)
está documentada en [`README.md`](../README.md).

## Checklist de release

1. **Verificación previa** (en local o mediante `.github/workflows/ci.yml`):
   ```bash
   # Reglas de Firestore (emulador propio, puertos 9199/8185)
   scripts/test-rules.sh

   # Cliente Android (requiere JDK 17 y Android SDK 36)
   cd android && ./gradlew compileDebugKotlin lintDebug assembleDebug

   # Backend legado Go + SQLite (si se modificó)
   gofmt -l .
   go vet ./...
   go build ./...
   go test -v ./...
   make smoke
   ```
2. **Confirmar que `firestore.rules` está alineado** con producción; si cambió,
   publicarlo con `scripts/publicar-reglas.sh` (solo cuando se solicite).
3. **Crear y empujar el tag** `vX.Y.Z`:
   ```bash
   git tag v0.3.0
   git push origin v0.3.0
   ```
   (También se puede disparar manualmente desde la pestaña *Actions* → *Release* → *Run workflow*.)
4. **Verificar el GitHub Release**:
   - Confirmar que el job `release` terminó en verde (incluye `apksigner verify --verbose --print-certs`).
   - Descargar `toka-0.3.0.apk` y `toka-0.3.0.apk.sha256` y comprobar el hash:
     ```bash
     sha256sum -c toka-0.3.0.apk.sha256
     ```
5. **Publicar en F-Droid privado ("Nuxapower Apps")** usando el **mismo APK**
   firmado descargado del release (o compilado con el mismo keystore,
   `-PtokaVersionName=0.3.0` y `-PtokaVersionCode=300`):
   ```bash
   scripts/publicar-apk.sh /ruta/a/toka-0.3.0.apk
   ```
   Verifica que el índice del repo F-Droid refleje el nuevo `versionCode`.

## Verificación de la firma y reproducibilidad local

```bash
# Compilar APK release en local (requiere android/keystore.properties y android/app/google-services.json)
cd android && ./gradlew assembleRelease -PtokaVersionName=0.3.0 -PtokaVersionCode=300

# Inspeccionar firma
"$ANDROID_SDK_ROOT/build-tools/36.0.0/apksigner" verify --verbose --print-certs \
  android/app/build/outputs/apk/release/app-release.apk
```

Conserva respaldos seguros de `android/release.jks` y
`android/keystore.properties` fuera del repositorio: perder la llave obliga a
los usuarios a desinstalar y reinstalar la aplicación.

## Referencias

- [`README.md`](../README.md) — estado del proyecto, Firebase y resumen de releases.
- [`CLAUDE.md`](../CLAUDE.md) — arquitectura vigente, modelo de datos y reglas.
- [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) — CI en pushes y pull requests.
- [`.github/workflows/release.yml`](../.github/workflows/release.yml) — build, firma, checksum y publicación.
