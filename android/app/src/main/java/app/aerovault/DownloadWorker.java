package app.aerovault;

import android.content.Context;
import android.content.pm.ServiceInfo;

import androidx.annotation.NonNull;
import androidx.work.BackoffPolicy;
import androidx.work.Constraints;
import androidx.work.Data;
import androidx.work.ExistingWorkPolicy;
import androidx.work.ForegroundInfo;
import androidx.work.NetworkType;
import androidx.work.OneTimeWorkRequest;
import androidx.work.OutOfQuotaPolicy;
import androidx.work.WorkManager;
import androidx.work.Worker;
import androidx.work.WorkerParameters;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.TimeUnit;

/** Downloads a file to the phone's Downloads folder, also after the app is closed. */
public class DownloadWorker extends Worker {
    public DownloadWorker(@NonNull Context c, @NonNull WorkerParameters p) {
        super(c, p);
    }

    static void start(Context c, String url, String disposition, String mime) {
        // the address of a zip of many files is longer than WorkManager takes
        File dir = new File(c.getFilesDir(), "downloads");
        dir.mkdirs();
        File job = new File(dir, System.nanoTime() + ".json");
        try (OutputStream out = new FileOutputStream(job)) {
            out.write(new JSONObject().put("url", url).put("disposition", disposition).put("mime", mime)
                    .toString().getBytes(StandardCharsets.UTF_8));
        } catch (IOException | JSONException e) {
            return;
        }
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(DownloadWorker.class)
                .setInputData(new Data.Builder().putString("job", job.getAbsolutePath()).build())
                .setConstraints(new Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .setBackoffCriteria(BackoffPolicy.LINEAR, 10, TimeUnit.SECONDS)
                .setExpedited(OutOfQuotaPolicy.RUN_AS_NON_EXPEDITED_WORK_REQUEST)
                .build();
        WorkManager.getInstance(c).enqueueUniqueWork("download-" + job.getName(), ExistingWorkPolicy.KEEP, w);
    }

    @NonNull
    @Override
    public ForegroundInfo getForegroundInfo() {
        return info("Starting…", 0, 0);
    }

    private ForegroundInfo info(String text, long done, long total) {
        int percent = total > 0 ? (int) (done * 100 / total) : 0;
        return new ForegroundInfo(Notify.DOWNLOAD_ID,
                Notify.progress(getApplicationContext(), "Downloading from AeroVault", text, percent, total > 0 ? 100 : 0, MainActivity.class),
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
    }

    @NonNull
    @Override
    public Result doWork() {
        Context c = getApplicationContext();
        File job = new File(String.valueOf(getInputData().getString("job")));
        JSONObject o;
        try (InputStream in = new FileInputStream(job)) {
            o = new JSONObject(Net.read(in));
        } catch (IOException | JSONException e) {
            return Result.success();
        }
        try {
            setForegroundAsync(getForegroundInfo()).get();
        } catch (Exception ignored) { // not allowed right now: it still downloads
        }
        String disposition = o.isNull("disposition") ? null : o.optString("disposition");
        String mime = o.isNull("mime") ? null : o.optString("mime");
        boolean finished = Downloads.run(c, o.optString("url"), disposition, mime, !isStopped() && getRunAttemptCount() >= 3, (name, done, total) -> {
            try {
                setForegroundAsync(info(name, done, total));
            } catch (Exception ignored) {
            }
            return !isStopped();
        });
        if (!finished) return Result.retry();
        job.delete();
        return Result.success();
    }
}
