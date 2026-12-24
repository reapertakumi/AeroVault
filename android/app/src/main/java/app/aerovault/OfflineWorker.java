package app.aerovault;

import android.content.Context;
import android.content.pm.ServiceInfo;

import androidx.annotation.NonNull;
import androidx.work.BackoffPolicy;
import androidx.work.Constraints;
import androidx.work.ExistingPeriodicWorkPolicy;
import androidx.work.ExistingWorkPolicy;
import androidx.work.ForegroundInfo;
import androidx.work.NetworkType;
import androidx.work.OneTimeWorkRequest;
import androidx.work.OutOfQuotaPolicy;
import androidx.work.PeriodicWorkRequest;
import androidx.work.WorkManager;
import androidx.work.Worker;
import androidx.work.WorkerParameters;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/** Downloads kept files, and fetches them again when they changed on AeroVault. */
public class OfflineWorker extends Worker {
    private static final String NOW = "offline-now", REGULAR = "offline-regular";

    public OfflineWorker(@NonNull Context c, @NonNull WorkerParameters p) {
        super(c, p);
    }

    private static Constraints online() {
        return new Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build();
    }

    /** Right away (or once AeroVault can be reached). */
    static void now(Context c) {
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(OfflineWorker.class)
                .setConstraints(online())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 1, TimeUnit.MINUTES)
                .setExpedited(OutOfQuotaPolicy.RUN_AS_NON_EXPEDITED_WORK_REQUEST)
                .build();
        WorkManager.getInstance(c).enqueueUniqueWork(NOW, ExistingWorkPolicy.REPLACE, w);
        schedule(c);
    }

    /** Every few hours while there are kept files. */
    static void schedule(Context c) {
        WorkManager wm = WorkManager.getInstance(c);
        if (Offline.list(c).isEmpty()) {
            wm.cancelUniqueWork(REGULAR);
            return;
        }
        PeriodicWorkRequest w = new PeriodicWorkRequest.Builder(OfflineWorker.class, 6, TimeUnit.HOURS)
                .setConstraints(new Constraints.Builder().setRequiredNetworkType(NetworkType.UNMETERED).build())
                .build();
        wm.enqueueUniquePeriodicWork(REGULAR, ExistingPeriodicWorkPolicy.KEEP, w);
    }

    @NonNull
    @Override
    public ForegroundInfo getForegroundInfo() {
        return new ForegroundInfo(Notify.OFFLINE_ID,
                Notify.progress(getApplicationContext(), "Saving files on this phone", "Downloading…", 0, 0, OfflineActivity.class),
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
    }

    @NonNull
    @Override
    public Result doWork() {
        Context c = getApplicationContext();
        if (Prefs.server(c).isEmpty()) return Result.success();
        List<Offline.Item> items = Offline.list(c);
        Map<String, Map<String, long[]>> dirs = new HashMap<>();
        boolean offline = false, again = false;
        for (Offline.Item it : items) {
            if (isStopped()) return Result.retry();
            try {
                Map<String, long[]> there = listing(c, dirs, Offline.parent(it.path));
                long[] st = there.get(Offline.base(it.path));
                if (st == null) {
                    it.state = it.have ? "No longer on AeroVault: this is the last copy" : "Not found on AeroVault";
                    Offline.update(c, it);
                    continue;
                }
                if (it.have && st[0] == it.size && st[1] == it.mtime && it.file(c).length() == it.size) {
                    if (!it.state.isEmpty()) {
                        it.state = "";
                        Offline.update(c, it);
                    }
                    continue;
                }
                download(c, it, st[0], st[1]);
            } catch (Uploader.Skip e) { // only this file: go on with the others
                it.state = (it.have ? "Could not be refreshed: " : "Could not be downloaded: ") + e.getMessage();
                Offline.update(c, it);
                again = true;
            } catch (IOException e) {
                offline = true;
                if (!it.have) {
                    it.state = "Waiting for AeroVault";
                    Offline.update(c, it);
                }
                break;
            } catch (Uploader.Stop e) {
                it.state = e.getMessage();
                Offline.update(c, it);
                return Result.success();
            }
        }
        return (offline || again) && getRunAttemptCount() < 6 ? Result.retry() : Result.success();
    }

    private static Map<String, long[]> listing(Context c, Map<String, Map<String, long[]>> cache, String dir) throws IOException, Uploader.Stop {
        Map<String, long[]> m = cache.get(dir);
        if (m != null) return m;
        m = new HashMap<>();
        Net.Resp r = Net.json(c, "GET", "/api/files?path=" + Net.enc(dir), null);
        if (r.code == 401) throw new Uploader.Stop("Signed out: open the app and sign in again.");
        if (r.ok()) {
            try {
                JSONArray a = new JSONObject(r.body).getJSONArray("entries");
                for (int i = 0; i < a.length(); i++) {
                    JSONObject e = a.getJSONObject(i);
                    if (!e.optBoolean("isDir")) m.put(e.getString("name"), new long[]{e.getLong("size"), e.optLong("mtime")});
                }
            } catch (org.json.JSONException e) {
                throw new IOException("unexpected answer");
            }
        } else if (r.code != 404) {
            throw Uploader.skip(r.code, r.body);
        }
        cache.put(dir, m);
        return m;
    }

    private void download(Context c, Offline.Item it, long size, long mtime) throws IOException {
        File dir = Offline.dir(c, it.path);
        dir.mkdirs();
        File tmp = new File(dir, ".download");
        HttpURLConnection con = Net.open(c, "GET", "/api/files/content?path=" + Net.enc(it.path));
        try {
            int code = con.getResponseCode();
            if (code != 200) throw Uploader.skip(code, con.getErrorStream() == null ? "" : Net.read(con.getErrorStream()));
            try (InputStream in = con.getInputStream(); OutputStream out = new FileOutputStream(tmp)) {
                byte[] buf = new byte[256 * 1024];
                int n;
                while ((n = in.read(buf)) > 0) {
                    if (isStopped()) throw new IOException("stopped");
                    out.write(buf, 0, n);
                }
            }
        } catch (IOException e) {
            tmp.delete();
            throw e;
        } finally {
            con.disconnect();
        }
        if (Offline.get(c, it.path) == null) { // removed meanwhile
            tmp.delete();
            return;
        }
        File f = it.file(c);
        if (!tmp.renameTo(f)) {
            tmp.delete();
            throw new IOException("cannot save the file");
        }
        it.have = true;
        it.size = f.length();
        it.mtime = mtime;
        it.state = "";
        Offline.update(c, it);
    }
}
