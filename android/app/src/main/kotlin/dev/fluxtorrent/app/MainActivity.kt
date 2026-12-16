package dev.fluxtorrent.app

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.ViewGroup
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Toast
import java.net.InetSocketAddress
import java.net.Socket

/**
 * Hosts the FluxTorrent UI: the Go server runs as a local process (see
 * [ServerService]) and this activity is just a browser pointed at it.
 */
class MainActivity : Activity() {

    private companion object {
        private const val REQUEST_NOTIFICATIONS = 1
    }

    private lateinit var web: WebView
    private val ui = Handler(Looper.getMainLooper())
    private var loaded = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        web = WebView(this).apply {
            settings.javaScriptEnabled = true
            settings.domStorageEnabled = true
            // Playback starts from a tap anyway, but leaving this on keeps the
            // player from needing a second tap after a poster image.
            settings.mediaPlaybackRequiresUserGesture = false
            webViewClient = WebViewClient()
        }
        setContentView(
            web,
            ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT),
        )

        startForegroundService(Intent(this, ServerService::class.java))
        requestNotificationPermission()
        waitForServer()
    }

    /**
     * Android 13+ hides the foreground-service notification until this is
     * granted, which would leave the user with no sign that the server is up.
     */
    private fun requestNotificationPermission() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) return
        requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQUEST_NOTIFICATIONS)
    }

    /**
     * The Go server needs a moment to bind before the WebView can load anything;
     * polling the port beats a fixed sleep on slow devices.
     */
    private fun waitForServer() {
        Thread {
            repeat(120) {
                if (portOpen()) {
                    ui.post {
                        if (!loaded) {
                            loaded = true
                            web.loadUrl("http://127.0.0.1:${ServerService.PORT}/")
                        }
                    }
                    return@Thread
                }
                Thread.sleep(250)
            }
            ui.post {
                Toast.makeText(this, R.string.server_timeout, Toast.LENGTH_LONG).show()
            }
        }.start()
    }

    private fun portOpen(): Boolean = try {
        Socket().use { it.connect(InetSocketAddress("127.0.0.1", ServerService.PORT), 250) }
        true
    } catch (e: Exception) {
        false
    }

    override fun onBackPressed() {
        if (web.canGoBack()) web.goBack() else super.onBackPressed()
    }

    override fun onDestroy() {
        web.destroy()
        super.onDestroy()
    }
}
