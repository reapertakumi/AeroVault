package app.aerovault;

import android.Manifest;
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


import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.text.DateFormat;
import java.util.Calendar;
import java.util.Date;
import java.util.List;
import java.util.concurrent.atomic.AtomicBoolean;

/** Uploads the photos and videos that are not on AeroVault yet. */
public class BackupWorker extends Worker {
    private static final AtomicBoolean running = new AtomicBoolean();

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
        } catch (Uploader.Offline e) {
            if (isStopped()) {
                paused(c);
                return Result.success();
            }
            Prefs.status(c, "Waiting for AeroVault: it can't be reached from here (" + reason(e.getCause()) + "). Photos are uploaded as soon as it can.");
            if (isRetry) return Result.retry();
            BackupScheduler.retryLater(c);
            return Result.success();
        } catch (Uploader.Stop e) {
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

    private void run(Context c) throws Uploader.Offline, Uploader.Stop {
        if (!canRead(c) && !canReadSome(c) && Prefs.trees(c).isEmpty()) throw new Uploader.Stop("AeroVault may not read your photos. Open Photo backup in the app and allow it.");
        DoneDb done = new DoneDb(c);
        try {
            List<Media.Item> all = canRead(c) || canReadSome(c) ? Media.list(c) : new java.util.ArrayList<>();
            List<Folders.Item> files = Folders.list(c);
            int total = 0;
            for (Media.Item it : all) if (!done.has(it.key)) total++;
            for (Folders.Item it : files) if (!done.has(it.key)) total++;
            if (total == 0) {
                Prefs.status(c, "Up to date · checked " + time());
                return;
            }
            Uploader up = new Uploader(c, this::isStopped);
            up.signedIn();
            try {
                setForegroundAsync(info("Backing up " + total + " photos and videos", 0, total)).get();
            } catch (Exception ignored) { // not allowed right now: carry on in the background
            }
            int n = 0, skipped = 0, skippedInRow = 0;
            String skippedWhy = "";
            for (Media.Item it : all) {
                if (isStopped()) {
                    paused(c);
                    return;
                }
                if (done.has(it.key)) continue;
                Prefs.status(c, BUSY + (n + 1) + " of " + total + ": " + it.name);
                setForegroundAsync(info(it.name, n, total));
                try {
                    String path = upload(c, up, it);
                    if (path != null) done.add(it.key, path);
                    skippedInRow = 0;
                } catch (Uploader.Skip e) { // only this one: go on with the others
                    skipped++;
                    skippedWhy = it.name + ": " + e.getMessage();
                    if (++skippedInRow >= 25) throw new Uploader.Offline(e); // it is not the files
                }
                n++;
            }
            for (Folders.Item it : files) {
                if (isStopped()) {
                    paused(c);
                    return;
                }
                if (done.has(it.key)) continue;
                Prefs.status(c, BUSY + (n + 1) + " of " + total + ": " + it.name);
                setForegroundAsync(info(it.name, n, total));
                try {
                    String path = Folders.upload(c, up, it);
                    if (path != null) done.add(it.key, path);
                    skippedInRow = 0;
                } catch (Uploader.Skip e) { // only this one: go on with the others
                    skipped++;
                    skippedWhy = it.name + ": " + e.getMessage();
                    if (++skippedInRow >= 25) throw new Uploader.Offline(e); // it is not the files
                }
                n++;
            }
            if (skipped > 0) {
                Prefs.status(c, (n - skipped) + " uploaded · " + skipped + (skipped == 1 ? " file" : " files") + " could not be uploaded and will be tried again (" + skippedWhy + ") · checked " + time());
            } else {
                Prefs.status(c, "Up to date · " + n + " uploaded · checked " + time());
            }
        } finally {
            done.close();
        }
    }

    static final String BUSY = "Backing up ";

    /** Android or the user stopped this run. */
    private static void paused(Context c) {
        Prefs.status(c, Prefs.backupOn(c) ? "Paused · goes on by itself when the phone allows it" : "");
    }

    static boolean busy() { return running.get(); }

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

    /** Uploads one item; returns its path on the server, or null to skip it. */
    private String upload(Context c, Uploader up, Media.Item it) throws Uploader.Offline, Uploader.Stop, Uploader.Skip {
        Calendar cal = Calendar.getInstance();
        cal.setTimeInMillis(it.taken);
        String folder = Prefs.folder(c).replaceAll("/+$", "");
        if (!folder.startsWith("/")) folder = "/" + folder;
        if (!Media.camera(it.relPath)) folder += "/" + Uploader.safeName(Media.label(it.relPath));
        String dir = String.format("%s/%04d/%02d", folder, cal.get(Calendar.YEAR), cal.get(Calendar.MONTH) + 1);
        Uri uri = original(c, it.uri);
        long size = length(c, uri, it.size);
        String path;
        try {
            path = up.upload(dir, it.name, size, it.taken, () -> c.getContentResolver().openInputStream(uri));
        } catch (java.io.FileNotFoundException e) {
            return null; // deleted from the phone meanwhile
        } catch (Uploader.Skip e) {
            throw e;
        } catch (IOException e) {
            throw new Uploader.Offline(e);
        }
        if (it.video) poster(c, it.uri, path);
        return path;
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
