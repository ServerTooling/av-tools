package io.github.servertooling.voicesimulator

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import android.widget.Toast
import org.json.JSONArray
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

class AppRelease(val version: String, val code: Long, val apkUrl: String)

/**
 * Updates the app from GitHub releases. Android only accepts an update signed with the same key as the
 * installed app, which is what makes the download safe. Every function blocks, so call them off the
 * main thread.
 */
object AppUpdate {
    private const val RELEASES = "https://api.github.com/repos/ServerTooling/av-tools/releases?per_page=50"
    /** The repository releases other apps too. The number is the version code. */
    private val TAG = Regex("""voice-simulator-v(\d+\.\d+\.(\d+))""")

    /** The newest release if it is newer than version code [installed]. */
    fun check(installed: Long): AppRelease? = newest(open(RELEASES) { it.reader().readText() }, installed)

    fun newest(json: String, installed: Long): AppRelease? {
        val releases = JSONArray(json)
        return (0 until releases.length()).map(releases::getJSONObject)
            .filter { !it.optBoolean("draft") && !it.optBoolean("prerelease") }
            .mapNotNull { release ->
                val (version, code) = TAG.matchEntire(release.getString("tag_name"))?.destructured
                    ?: return@mapNotNull null
                val assets = release.getJSONArray("assets")
                val apk = (0 until assets.length()).map(assets::getJSONObject)
                    .firstOrNull { it.getString("name").endsWith(".apk") } ?: return@mapNotNull null
                AppRelease(version, code.toLong(), apk.getString("browser_download_url"))
            }
            .filter { it.code > installed }
            .maxByOrNull { it.code }
    }

    /** Downloads [release] and hands it to Android, which reports back to [UpdateResult]. */
    fun install(context: Context, release: AppRelease) {
        val apk = File(context.cacheDir, "update.apk")
        open(release.apkUrl) { input -> apk.outputStream().use { input.copyTo(it) } }
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        params.setAppPackageName(context.packageName)
        if (Build.VERSION.SDK_INT >= 31) {
            // Android still asks the first time, and then trusts the app to update itself.
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        val id = installer.createSession(params)
        try {
            installer.openSession(id).use { session ->
                session.openWrite("update.apk", 0, apk.length()).use { out ->
                    apk.inputStream().use { it.copyTo(out) }
                    session.fsync(out)
                }
                // Mutable, because Android adds the result to it.
                val mutable = if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0
                val result = PendingIntent.getBroadcast(
                    context, id, Intent(context, UpdateResult::class.java),
                    PendingIntent.FLAG_UPDATE_CURRENT or mutable,
                )
                session.commit(result.intentSender)
            }
        } catch (e: Exception) {
            installer.abandonSession(id)
            throw e
        } finally {
            apk.delete()
        }
    }

    private fun <T> open(url: String, read: (java.io.InputStream) -> T): T {
        val connection = URL(url).openConnection() as HttpURLConnection
        connection.connectTimeout = 15_000
        connection.readTimeout = 30_000
        connection.setRequestProperty("User-Agent", "voice-simulator") // GitHub requires one
        try {
            if (connection.responseCode != 200) throw IOException("GitHub answered with code ${connection.responseCode}")
            return connection.inputStream.use(read)
        } finally {
            connection.disconnect()
        }
    }
}

/** Shows Android's own question when it has one, or says why the update failed. */
class UpdateResult : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)) {
            PackageInstaller.STATUS_SUCCESS, PackageInstaller.STATUS_FAILURE_ABORTED -> Unit
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val question = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT) ?: return
                context.startActivity(question.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
            else -> {
                val reason = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                Toast.makeText(context, "The update wasn't installed. $reason", Toast.LENGTH_LONG).show()
            }
        }
    }
}
