package app.aerovault;

import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;

import androidx.annotation.NonNull;
import androidx.work.BackoffPolicy;
import androidx.work.Constraints;
import androidx.work.Data;
import androidx.work.ForegroundInfo;
import androidx.work.NetworkType;
import androidx.work.OneTimeWorkRequest;
import androidx.work.OutOfQuotaPolicy;
import androidx.work.WorkManager;
import androidx.work.Worker;
import androidx.work.WorkerParameters;

import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.util.Arrays;
import java.util.concurrent.TimeUnit;

/** Uploads files shared to AeroVault from other apps; waits for the server if needed. */
public class ShareWorker extends Worker {
    public ShareWorker(@NonNull Context c, @NonNull WorkerParameters p) {
        super(c, p);
    }

    static void enqueue(Context c, File dir, String to) {
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(ShareWorker.class)
                .setInputData(new Data.Builder().putString("dir", dir.getAbsolutePath()).putString("to", to).build())
                .setConstraints(new Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .setExpedited(OutOfQuotaPolicy.RUN_AS_NON_EXPEDITED_WORK_REQUEST)
                .build();
        WorkManager.getInstance(c).enqueue(w);
    }

    @NonNull
    @Override
    public ForegroundInfo getForegroundInfo() {
        return info("Uploading…", 0, 0);
    }

    private ForegroundInfo info(String text, int done, int total) {
        return new ForegroundInfo(Notify.SHARE_ID, Notify.progress(getApplicationContext(), "Uploading to AeroVault", text, done, total, MainActivity.class),
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
    }

    @NonNull
    @Override
    public Result doWork() {
        Context c = getApplicationContext();
        File dir = new File(getInputData().getString("dir"));
        String to = getInputData().getString("to");
        File[] files = dir.listFiles();
        if (files == null || files.length == 0) {
            dir.delete();
            return Result.success();
        }
        Arrays.sort(files);
        try {
            setForegroundAsync(info("Uploading " + files.length + (files.length == 1 ? " file" : " files"), 0, files.length));
        } catch (Exception ignored) { // not allowed from the background: upload anyway
        }
        Uploader up = new Uploader(c, this::isStopped);
        int done = 0;
        try {
            up.signedIn();
            for (File f : files) {
                if (isStopped()) return Result.retry();
                try {
                    up.upload(to, f.getName(), f.length(), 0, () -> new FileInputStream(f));
                } catch (java.io.FileNotFoundException e) {
                    // gone from the cache: skip
                } catch (IOException e) {
                    throw new Uploader.Offline(e);
                }
                f.delete(); // uploaded: retries only send the rest
                done++;
                try {
                    setForegroundAsync(info(done + " of " + files.length, done, files.length));
                } catch (Exception ignored) {
                }
            }
        } catch (Uploader.Offline e) {
            if (getRunAttemptCount() == 0) {
                done(c, "Waiting for AeroVault", "It can't be reached right now. The upload to " + to + " starts by itself when it can.", false);
            }
            return Result.retry();
        } catch (Uploader.Stop e) {
            done(c, "Upload stopped", e.getMessage(), false);
            deleteAll(dir);
            return Result.failure();
        }
        deleteAll(dir);
        int n = files.length;
        done(c, n == 1 ? "Uploaded to AeroVault" : "Uploaded " + n + " files to AeroVault", "In " + to, true);
        return Result.success();
    }

    private static void deleteAll(File dir) {
        File[] l = dir.listFiles();
        if (l != null) for (File f : l) f.delete();
        dir.delete();
    }

    private static void done(Context c, String title, String text, boolean ok) {
        Notify.channels(c);
        Intent open = new Intent(c, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        Notification n = new Notification.Builder(c, ok ? Notify.BACKUP : Notify.ALERTS)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle(title)
                .setContentText(text)
                .setStyle(new Notification.BigTextStyle().bigText(text))
                .setAutoCancel(true)
                .setContentIntent(PendingIntent.getActivity(c, 3, open, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT))
                .build();
        try {
            c.getSystemService(NotificationManager.class).notify(Notify.SHARE_DONE_ID, n);
        } catch (SecurityException ignored) {
        }
    }
}
