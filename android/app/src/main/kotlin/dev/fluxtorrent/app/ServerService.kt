package dev.fluxtorrent.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.os.IBinder
import android.util.Log
import java.io.File

/**
 * Runs the bundled Go server as a child process and keeps it alive.
 *
 * The binary is packaged as `libfluxtorrent.so` so Android unpacks it into the
 * native library directory: since Android 10 the app data directory is mounted
 * no-exec, but that directory stays executable.
 */
class ServerService : Service() {

    companion object {
        const val PORT = 7001
        private const val CHANNEL_ID = "fluxtorrent-server"
        private const val NOTIFICATION_ID = 1
        private const val TAG = "FluxTorrent"

        /** Consecutive crashes before the watchdog stops trying. */
        private const val MAX_RESTARTS = 5

        /** A run longer than this resets the crash counter. */
        private const val HEALTHY_RUN_MS = 60_000L
    }

    private var server: Process? = null
    private var restarts = 0

    @Volatile
    private var stopping = false

    override fun onCreate() {
        super.onCreate()
        createChannel()
        startForeground(NOTIFICATION_ID, buildNotification(getString(R.string.notification_text)))
        startServer()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int = START_STICKY

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onDestroy() {
        stopping = true
        server?.destroy()
        server = null
        super.onDestroy()
    }

    private fun startServer() {
        if (stopping || server != null) return

        val binary = File(applicationInfo.nativeLibraryDir, "libfluxtorrent.so")
        if (!binary.canExecute()) {
            Log.e(TAG, "server binary missing or not executable: $binary")
            updateNotification(getString(R.string.notification_failed))
            return
        }

        val configDir = File(filesDir, "config").apply { mkdirs() }
        // App-specific external storage needs no permission and is where the
        // user can actually find the downloads over USB.
        val downloads = File(getExternalFilesDir(null) ?: filesDir, "downloads").apply { mkdirs() }

        val pb = ProcessBuilder(binary.absolutePath)
        pb.environment().apply {
            // Container defaults (/config, /downloads) are not writable here, so
            // every path the server uses has to be injected.
            put("FT_CONFIG_DIR", configDir.absolutePath)
            put("FT_CACHE_PATH", downloads.absolutePath)
            put("FT_CACHE_MODE", "disk")
            put("FT_CACHE_SIZE_MB", "256")
            // Localhost only: the UI runs in the WebView, nothing else should reach it.
            put("FT_LISTEN_HOST", "127.0.0.1")
            put("FT_LISTEN_PORT", PORT.toString())
        }
        pb.redirectErrorStream(true)
        pb.redirectOutput(ProcessBuilder.Redirect.appendTo(File(configDir, "fluxtorrent.log")))

        val started = try {
            pb.start()
        } catch (e: Exception) {
            Log.e(TAG, "server failed to start", e)
            updateNotification(getString(R.string.notification_failed))
            return
        }
        server = started
        Log.i(TAG, "server started (pid ${started.pid()})")
        Thread { watch(started) }.start()
    }

    /**
     * Watches the server process. Android may kill a child process on its own —
     * aggressive battery savers do it routinely — and without this the service
     * would look healthy while the WebView spins forever on a dead port.
     */
    private fun watch(p: Process) {
        val startedAt = System.currentTimeMillis()
        val code = p.waitFor()
        if (server === p) server = null
        if (stopping) return

        Log.w(TAG, "server exited (code $code)")
        if (System.currentTimeMillis() - startedAt > HEALTHY_RUN_MS) restarts = 0
        restarts++
        if (restarts > MAX_RESTARTS) {
            Log.e(TAG, "server keeps exiting; giving up after $MAX_RESTARTS restarts")
            updateNotification(getString(R.string.notification_failed))
            return
        }
        Thread.sleep(2000L * restarts)
        startServer()
    }

    private fun createChannel() {
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.channel_name),
            NotificationManager.IMPORTANCE_LOW,
        )
        getSystemService(NotificationManager::class.java).createNotificationChannel(channel)
    }

    private fun buildNotification(text: String): Notification =
        Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(text)
            .setSmallIcon(android.R.drawable.stat_sys_download)
            .setOngoing(true)
            .build()

    private fun updateNotification(text: String) {
        val nm = getSystemService(NotificationManager::class.java)
        nm.notify(NOTIFICATION_ID, buildNotification(text))
    }
}
