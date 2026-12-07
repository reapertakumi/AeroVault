package app.aerovault;

import android.Manifest;
import android.content.ContentResolver;
import android.content.Context;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.content.res.AssetFileDescriptor;
import android.graphics.Bitmap;
import android.net.Uri;
import android.provider.MediaStore;
import android.util.Size;

import androidx.annotation.NonNull;
import androidx.work.ExistingWorkPolicy;
import androidx.work.ForegroundInfo;
import androidx.work.Worker;
import androidx.work.WorkerParameters;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.text.DateFormat;
import java.util.Calendar;
import java.util.Date;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;

/** Uploads the photos and videos that are not on AeroVault yet. */
public class BackupWorker extends Worker {
    private static final AtomicBoolean running = new AtomicBoolean();
    private static final long SMALL = 16L << 20; // like the web app: one request up to this size

    /** The server could not be reached; try again later. */
    static final class Offline extends Exception {
        Offline(Throwable cause) { super(cause); }
    }

    /** The user has to act (signed out, storage full). */
    static final class Stop extends Exception {
        Stop(String msg) { super(msg); }
    }

    private final Map<String, Map<String, Long>> dirs = new HashMap<>();

    public BackupWorker(@NonNull Context c, @NonNull WorkerParameters p) {
        super(c, p);
    }

    @NonNull
    @Override
    public ForegroundInfo getForegroundInfo() {
        return info("Looking for new photos…", 0, 0);
    }

    private ForegroundInfo info(String text, int done, int total) {
        return new ForegroundInfo(Notify.PROGRESS_ID, Notify.progress(getApplicationContext(), text, done, total),
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
    }

    @NonNull
    @Override
    public Result doWork() {
        Context c = getApplicationContext();
        if (!Prefs.backupOn(c) || Prefs.server(c).isEmpty()) return Result.success();
        boolean isRetry = getTags().contains(BackupScheduler.TAG_RETRY);
        if (getTags().contains(BackupScheduler.TAG_NEW)) {
            BackupScheduler.watchNew(c, ExistingWorkPolicy.APPEND_OR_REPLACE); // keep watching for the next photo
        }
        if (!running.compareAndSet(false, true)) return Result.success(); // another run is busy
        try {
            run(c);
            Notify.clearAlert(c);
            return Result.success();
        } catch (Offline e) {
            Prefs.status(c, "Waiting for AeroVault: it can't be reached from here (" + reason(e.getCause()) + "). Photos are uploaded as soon as it can.");
            if (isRetry) return Result.retry();
            BackupScheduler.retryLater(c);
            return Result.success();
        } catch (Stop e) {
            Prefs.status(c, e.getMessage());
            Notify.alert(c, "Photo backup stopped", e.getMessage());
            return Result.success();
        } catch (RuntimeException e) {
            Prefs.status(c, "Backup error: " + e);
            return Result.failure();
        } finally {
            running.set(false);
        }
    }

    private static String reason(Throwable t) {
        String m = t == null ? null : t.getMessage();
        return m == null ? "no connection" : m;
    }

    private void run(Context c) throws Offline, Stop {
        if (!canRead(c) && !canReadSome(c)) throw new Stop("AeroVault may not read your photos. Open Photo backup in the app and allow it.");
        DoneDb done = new DoneDb(c);
        try {
            List<Media.Item> all = Media.list(c);
            int total = 0;
            for (Media.Item it : all) if (!done.has(it.key)) total++;
            if (total == 0) {
                Prefs.status(c, "Up to date · checked " + time());
                return;
            }
            signedIn(c);
            try {
                setForegroundAsync(info("Backing up " + total + " photos and videos", 0, total)).get();
            } catch (Exception ignored) { // not allowed right now: carry on in the background
            }
            int n = 0;
            for (Media.Item it : all) {
                if (isStopped()) return;
                if (done.has(it.key)) continue;
                Prefs.status(c, "Backing up " + (n + 1) + " of " + total + ": " + it.name);
                setForegroundAsync(info(it.name, n, total));
                String path = upload(c, it);
                if (path != null) done.add(it.key, path);
                n++;
            }
            Prefs.status(c, "Up to date · " + n + " uploaded · checked " + time());
        } finally {
            done.close();
        }
    }

    private static String time() {
        return DateFormat.getTimeInstance(DateFormat.SHORT).format(new Date());
    }

    static boolean canRead(Context c) {
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            return c.checkSelfPermission(Manifest.permission.READ_MEDIA_IMAGES) == PackageManager.PERMISSION_GRANTED;
        }
        return c.checkSelfPermission(Manifest.permission.READ_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED;
    }

    /** Android 14+: the user allowed only the photos they picked. */
    static boolean canReadSome(Context c) {
        return android.os.Build.VERSION.SDK_INT >= 34
                && c.checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED) == PackageManager.PERMISSION_GRANTED;
    }

    /** Checks the sign-in still works (and renews the cookie). */
    private void signedIn(Context c) throws Offline, Stop {
        Net.Resp r;
        try {
            r = Net.json(c, "GET", "/api/me", null);
        } catch (IOException e) {
            throw new Offline(e);
        }
        if (r.code == 401) throw new Stop("You are signed out of AeroVault on this phone. Open the app and sign in to continue the backup.");
        if (!r.ok()) throw new Offline(new IOException("HTTP " + r.code));
    }

    /** Names in a folder on the server, with their sizes (cached for this run). */
    private Map<String, Long> listing(Context c, String dir) throws Offline, Stop {
        Map<String, Long> m = dirs.get(dir);
        if (m != null) return m;
        m = new HashMap<>();
        try {
            Net.Resp r = Net.json(c, "GET", "/api/files?path=" + Net.enc(dir), null);
            if (r.code == 401) throw new Stop("You are signed out of AeroVault on this phone. Open the app and sign in to continue the backup.");
            if (r.ok()) {
                JSONArray a = new JSONObject(r.body).getJSONArray("entries");
                for (int i = 0; i < a.length(); i++) {
                    JSONObject e = a.getJSONObject(i);
                    m.put(e.getString("name").toLowerCase(), e.optBoolean("isDir") ? -1L : e.getLong("size"));
                }
            } else if (r.code != 404) {
                throw new Offline(new IOException("HTTP " + r.code));
            }
        } catch (IOException e) {
            throw new Offline(e);
        } catch (org.json.JSONException e) {
            throw new Offline(new IOException("unexpected answer"));
        }
        dirs.put(dir, m);
        return m;
    }

    /** Uploads one item; returns its path on the server, or null to skip it. */
    private String upload(Context c, Media.Item it) throws Offline, Stop {
        Calendar cal = Calendar.getInstance();
        cal.setTimeInMillis(it.taken);
        String folder = Prefs.folder(c).replaceAll("/+$", "");
        if (!folder.startsWith("/")) folder = "/" + folder;
        String dir = String.format("%s/%04d/%02d", folder, cal.get(Calendar.YEAR), cal.get(Calendar.MONTH) + 1);
        Map<String, Long> there = listing(c, dir);
        String name = safeName(it.name);
        Long have = there.get(name.toLowerCase());
        if (have != null && have == it.size) return dir + "/" + name; // already there (backed up before)
        for (int i = 2; have != null; i++) { // a different file with the same name
            int dot = it.name.lastIndexOf('.');
            String base = dot > 0 ? name.substring(0, dot) : name, ext = dot > 0 ? name.substring(dot) : "";
            name = base + " (" + i + ")" + ext;
            have = there.get(name.toLowerCase());
            if (have != null && have == it.size) return dir + "/" + name;
        }
        String path = dir + "/" + name;
        Uri uri = original(c, it.uri);
        long size = length(c, uri, it.size);
        try {
            if (size <= SMALL) putSmall(c, uri, path, size, it.taken);
            else putChunked(c, uri, path, size, it.taken);
        } catch (java.io.FileNotFoundException e) {
            return null; // deleted from the phone meanwhile
        } catch (IOException e) {
            throw new Offline(e);
        }
        there.put(name.toLowerCase(), size);
        if (it.video) poster(c, it.uri, path);
        return path;
    }

    private static String safeName(String n) {
        return n.replace('/', '_').replace('\\', '_');
    }

    /** With the photo's location kept (Android removes it otherwise). */
    private static Uri original(Context c, Uri u) {
        if (c.checkSelfPermission(Manifest.permission.ACCESS_MEDIA_LOCATION) == PackageManager.PERMISSION_GRANTED) {
            try {
                return MediaStore.setRequireOriginal(u);
            } catch (Exception ignored) {
            }
        }
        return u;
    }

    private static long length(Context c, Uri u, long fallback) {
        try (AssetFileDescriptor fd = c.getContentResolver().openAssetFileDescriptor(u, "r")) {
            if (fd != null && fd.getLength() > 0) return fd.getLength();
        } catch (Exception ignored) {
        }
        return fallback;
    }

    private void check(HttpURLConnection con, int code) throws IOException, Stop {
        if (code == 401) throw new Stop("You are signed out of AeroVault on this phone. Open the app and sign in to continue the backup.");
        if (code == 507) throw new Stop("Your AeroVault storage is full. Free some space (or ask the admin for more) and the backup carries on.");
        if (code >= 400) {
            String msg = Net.read(con.getErrorStream());
            throw new IOException("HTTP " + code + " " + msg);
        }
    }

    private void putSmall(Context c, Uri uri, String path, long size, long mtime) throws IOException, Stop {
        HttpURLConnection con = Net.open(c, "PUT", "/api/files/content?path=" + Net.enc(path) + "&overwrite=0&mtime=" + mtime);
        try {
            con.setDoOutput(true);
            con.setRequestProperty("Content-Type", "application/octet-stream");
            con.setFixedLengthStreamingMode(size);
            ContentResolver cr = c.getContentResolver();
            try (InputStream in = cr.openInputStream(uri); OutputStream out = con.getOutputStream()) {
                if (in == null) throw new java.io.FileNotFoundException(uri.toString());
                copy(in, out, size);
            }
            check(con, con.getResponseCode());
            Net.keepCookies(c, con);
        } finally {
            con.disconnect();
        }
    }

    private void putChunked(Context c, Uri uri, String path, long size, long mtime) throws IOException, Stop {
        JSONObject req = new JSONObject();
        String id;
        long chunk;
        try {
            req.put("path", path).put("size", size).put("overwrite", false);
            Net.Resp r = Net.json(c, "POST", "/api/uploads", req.toString());
            if (r.code == 401 || r.code == 507) throw new Stop(r.code == 401
                    ? "You are signed out of AeroVault on this phone. Open the app and sign in to continue the backup."
                    : "Your AeroVault storage is full. Free some space and the backup carries on.");
            if (!r.ok()) throw new IOException("HTTP " + r.code + " " + r.body);
            JSONObject o = new JSONObject(r.body);
            id = o.getString("id");
            chunk = o.getLong("chunkSize");
        } catch (org.json.JSONException e) {
            throw new IOException(e);
        }
        boolean finished = false;
        try (InputStream in = c.getContentResolver().openInputStream(uri)) {
            if (in == null) throw new java.io.FileNotFoundException(uri.toString());
            for (long off = 0; off < size; off += chunk) {
                if (isStopped()) throw new IOException("stopped");
                long n = Math.min(chunk, size - off);
                HttpURLConnection con = Net.open(c, "PUT", "/api/uploads/" + Net.enc(id) + "?offset=" + off);
                try {
                    con.setDoOutput(true);
                    con.setRequestProperty("Content-Type", "application/octet-stream");
                    con.setFixedLengthStreamingMode(n);
                    try (OutputStream out = con.getOutputStream()) {
                        copy(in, out, n);
                    }
                    check(con, con.getResponseCode());
                } finally {
                    con.disconnect();
                }
            }
            Net.Resp r = Net.json(c, "POST", "/api/uploads/" + Net.enc(id) + "/finish?overwrite=0&mtime=" + mtime, null);
            if (!r.ok()) throw new IOException("HTTP " + r.code + " " + r.body);
            finished = true;
        } finally {
            if (!finished) {
                try {
                    Net.json(c, "DELETE", "/api/uploads/" + Net.enc(id), null);
                } catch (IOException ignored) {
                }
            }
        }
    }

    /** Copies exactly n bytes. */
    private static void copy(InputStream in, OutputStream out, long n) throws IOException {
        byte[] buf = new byte[256 * 1024];
        while (n > 0) {
            int r = in.read(buf, 0, (int) Math.min(buf.length, n));
            if (r < 0) throw new IOException("the file got shorter while uploading");
            out.write(buf, 0, r);
            n -= r;
        }
    }

    /** The server can't make video thumbnails itself: send the phone's. */
    private static void poster(Context c, Uri uri, String path) {
        try {
            Bitmap b = c.getContentResolver().loadThumbnail(uri, new Size(640, 640), null);
            ByteArrayOutputStream jpg = new ByteArrayOutputStream();
            b.compress(Bitmap.CompressFormat.JPEG, 80, jpg);
            Net.call(c, "POST", "/api/thumb?path=" + Net.enc(path), jpg.toByteArray(), "image/jpeg");
        } catch (Exception ignored) { // the poster is made when the video is first viewed instead
        }
    }
}
