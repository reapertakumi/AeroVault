package app.aerovault;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;

import org.json.JSONObject;

import java.net.HttpURLConnection;
import java.net.URL;

/**
 * Tells the user when a newer app is out. GitHub's latest release carries a
 * version.json next to the APK; it is read at most once a day.
 */
final class Updates {
    private Updates() {}

    static final String LATEST = "https://github.com/reapertakumi/AeroVault/releases/latest/download/version.json";
    private static final long DAY = 24L * 3600 * 1000;

    static void check(Activity a, boolean force) {
        long last = Prefs.get(a).getLong("updateCheckedAt", 0);
        if (!force && System.currentTimeMillis() - last < DAY) return;
        new Thread(() -> {
            JSONObject v;
            try {
                v = fetch();
            } catch (Exception e) {
                return; // no internet: next time
            }
            Prefs.get(a).edit().putLong("updateCheckedAt", System.currentTimeMillis()).apply();
            int code = v.optInt("versionCode");
            if (code <= BuildConfig.VERSION_CODE) return;
            if (!force && code == Prefs.get(a).getInt("updateSkipped", 0)) return;
            a.runOnUiThread(() -> show(a, v, code));
        }).start();
    }

    private static JSONObject fetch() throws Exception {
        HttpURLConnection con = (HttpURLConnection) new URL(LATEST).openConnection();
        con.setConnectTimeout(15000);
        con.setReadTimeout(15000);
        con.setInstanceFollowRedirects(true);
        try {
            if (con.getResponseCode() != 200) throw new Exception("HTTP " + con.getResponseCode());
            return new JSONObject(Net.read(con.getInputStream()));
        } finally {
            con.disconnect();
        }
    }

    private static void show(Activity a, JSONObject v, int code) {
        if (a.isFinishing() || a.isDestroyed()) return;
        String name = v.optString("versionName", "a new version");
        String notes = v.optString("notes", "").trim();
        String url = v.optString("url", "https://github.com/reapertakumi/AeroVault/releases/latest");
        new AlertDialog.Builder(a)
                .setTitle("AeroVault " + name + " is out")
                .setMessage((notes.isEmpty() ? "" : notes + "\n\n")
                        + "You have " + BuildConfig.VERSION_NAME + ". Download the new app and open it: it installs over this one and keeps your settings.")
                .setPositiveButton("Download", (d, w) -> {
                    try {
                        a.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
                    } catch (ActivityNotFoundException ignored) {
                    }
                })
                .setNegativeButton("Not now", null)
                .setNeutralButton("Skip this one", (d, w) -> Prefs.get(a).edit().putInt("updateSkipped", code).apply())
                .show();
    }
}
