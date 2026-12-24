package app.aerovault;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;
import android.widget.FrameLayout;
import android.widget.ProgressBar;
import android.widget.Toast;

import androidx.core.content.FileProvider;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Finds and installs a newer app. The GitHub release this app came from
 * (BuildConfig.CHANNEL) carries a version.json next to the APK; it is read at
 * most once a day, or when the user asks, who then always gets an answer.
 */
final class Updates {
    private Updates() {}

    private static final String RELEASES = "https://github.com/reapertakumi/AeroVault/releases/";
    private static final long DAY = 24L * 3600 * 1000;

    /** Nothing has been released on this channel yet. */
    private static final class None extends IOException {}

    private static String page() {
        return "latest".equals(BuildConfig.CHANNEL) ? RELEASES + "latest" : RELEASES + "tag/" + BuildConfig.CHANNEL;
    }

    private static String file(String name) {
        return RELEASES + ("latest".equals(BuildConfig.CHANNEL) ? "latest/download/" : "download/" + BuildConfig.CHANNEL + "/") + name;
    }

    static void check(Activity a, boolean asked) {
        long last = Prefs.get(a).getLong("updateCheckedAt", 0);
        if (!asked && System.currentTimeMillis() - last < DAY) return;
        if (asked) Toast.makeText(a, "Looking for a newer app…", Toast.LENGTH_SHORT).show();
        new Thread(() -> {
            JSONObject v;
            try {
                v = fetch();
            } catch (None e) {
                if (asked) tell(a, "No update", "You have " + BuildConfig.VERSION_NAME + ", and nothing newer has been released.");
                return;
            } catch (Exception e) {
                if (asked) tell(a, "Could not check", "GitHub did not answer. Is the phone online?\n\n(" + e.getMessage() + ")");
                return; // else: next time
            }
            Prefs.get(a).edit().putLong("updateCheckedAt", System.currentTimeMillis()).apply();
            int code = v.optInt("versionCode");
            if (code <= BuildConfig.VERSION_CODE) {
                if (asked) tell(a, "You have the newest app", "Version " + BuildConfig.VERSION_NAME + ".");
                return;
            }
            if (!asked && code == Prefs.get(a).getInt("updateSkipped", 0)) return;
            on(a, () -> offer(a, v, code));
        }).start();
    }

    private static void on(Activity a, Runnable r) {
        a.runOnUiThread(() -> {
            if (!a.isFinishing() && !a.isDestroyed()) r.run();
        });
    }

    private static void tell(Activity a, String title, String text) {
        on(a, () -> new AlertDialog.Builder(a).setTitle(title).setMessage(text).setPositiveButton("OK", null).show());
    }

    private static HttpURLConnection get(String url) throws IOException {
        HttpURLConnection con = (HttpURLConnection) new URL(url).openConnection();
        con.setConnectTimeout(15000);
        con.setReadTimeout(30000);
        con.setInstanceFollowRedirects(true);
        con.setUseCaches(false);
        int code = con.getResponseCode();
        if (code == 200) return con;
        con.disconnect();
        if (code == 404) throw new None();
        throw new IOException("HTTP " + code);
    }

    private static JSONObject fetch() throws Exception {
        HttpURLConnection con = get(file("version.json"));
        try {
            return new JSONObject(Net.read(con.getInputStream()));
        } finally {
            con.disconnect();
        }
    }

    private static void offer(Activity a, JSONObject v, int code) {
        String name = v.optString("versionName", "a new version");
        String notes = v.optString("notes", "").trim();
        new AlertDialog.Builder(a)
                .setTitle("A newer app is out")
                .setMessage("Version " + name + ". You have " + BuildConfig.VERSION_NAME + "."
                        + (notes.isEmpty() ? "" : "\n\n" + notes)
                        + "\n\nIt installs over this one and keeps your settings.")
                .setPositiveButton("Update", (d, w) -> download(a))
                .setNegativeButton("Not now", null)
                .setNeutralButton("Skip this one", (d, w) -> Prefs.get(a).edit().putInt("updateSkipped", code).apply())
                .show();
    }

    private static void download(Activity a) {
        ProgressBar bar = new ProgressBar(a, null, android.R.attr.progressBarStyleHorizontal);
        bar.setIndeterminate(true);
        FrameLayout box = new FrameLayout(a);
        int pad = (int) (24 * a.getResources().getDisplayMetrics().density);
        box.setPadding(pad, pad / 2, pad, 0);
        box.addView(bar);
        AtomicBoolean stop = new AtomicBoolean();
        AlertDialog dlg = new AlertDialog.Builder(a)
                .setTitle("Downloading the update…")
                .setView(box)
                .setCancelable(false)
                .setNegativeButton("Cancel", (d, w) -> stop.set(true))
                .show();
        new Thread(() -> {
            File dir = new File(a.getCacheDir(), "update"), apk = new File(dir, "AeroVault.apk");
            String wrong = null;
            try {
                if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException("no space for it");
                HttpURLConnection con = get(file("AeroVault.apk"));
                try (InputStream in = con.getInputStream(); OutputStream out = new FileOutputStream(apk)) {
                    long total = con.getContentLengthLong(), done = 0;
                    int shown = -1, n;
                    byte[] buf = new byte[64 * 1024];
                    while (!stop.get() && (n = in.read(buf)) > 0) {
                        out.write(buf, 0, n);
                        done += n;
                        int pct = total > 0 ? (int) (done * 100 / total) : -1;
                        if (pct != shown) {
                            shown = pct;
                            a.runOnUiThread(() -> {
                                bar.setIndeterminate(false);
                                bar.setProgress(pct);
                            });
                        }
                    }
                    if (!stop.get() && total > 0 && done != total) throw new IOException("the connection broke off");
                } finally {
                    con.disconnect();
                }
            } catch (Exception e) {
                wrong = String.valueOf(e.getMessage());
            }
            final String error = wrong;
            on(a, () -> {
                dlg.dismiss();
                if (stop.get()) return;
                if (error != null) browser(a, error);
                else install(a, apk);
            });
        }).start();
    }

    /** Hands the APK to Android, which asks the user and checks who signed it. */
    private static void install(Activity a, File apk) {
        Uri u = FileProvider.getUriForFile(a, a.getPackageName() + ".files", apk);
        try {
            a.startActivity(new Intent(Intent.ACTION_VIEW)
                    .setDataAndType(u, "application/vnd.android.package-archive")
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION));
        } catch (ActivityNotFoundException | SecurityException e) {
            browser(a, "Android did not open it");
        }
    }

    private static void browser(Activity a, String why) {
        new AlertDialog.Builder(a)
                .setTitle("The update did not work")
                .setMessage(why + ". You can also download it in your browser and open it from there.")
                .setPositiveButton("Open the browser", (d, w) -> {
                    try {
                        a.startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(page())));
                    } catch (ActivityNotFoundException ignored) {
                    }
                })
                .setNegativeButton("Close", null)
                .show();
    }
}
