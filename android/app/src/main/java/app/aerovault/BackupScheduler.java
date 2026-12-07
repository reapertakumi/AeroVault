package app.aerovault;

import android.content.Context;
import android.provider.MediaStore;

import androidx.work.Constraints;
import androidx.work.ExistingPeriodicWorkPolicy;
import androidx.work.ExistingWorkPolicy;
import androidx.work.NetworkType;
import androidx.work.OneTimeWorkRequest;
import androidx.work.OutOfQuotaPolicy;
import androidx.work.PeriodicWorkRequest;
import androidx.work.WorkManager;

import java.util.concurrent.TimeUnit;

/**
 * When backups run: soon after a new photo appears, every hour anyway, and
 * on "Back up now". Android holds them back until the network (Wi-Fi if
 * asked) and charging conditions are met, so photos taken away from home
 * wait and go up once the phone is back.
 */
final class BackupScheduler {
    private BackupScheduler() {}

    static final String PERIODIC = "backup-periodic";
    static final String NEW_MEDIA = "backup-new";
    static final String NOW = "backup-now";
    static final String RETRY = "backup-retry";
    static final String TAG_NEW = "new-media";
    static final String TAG_RETRY = "retry";

    private static Constraints.Builder base(Context c) {
        return new Constraints.Builder()
                .setRequiredNetworkType(Prefs.wifiOnly(c) ? NetworkType.UNMETERED : NetworkType.CONNECTED)
                .setRequiresCharging(Prefs.charging(c));
    }

    /** Sets up (or removes) the scheduled work to match the settings. */
    static void apply(Context c) {
        WorkManager wm = WorkManager.getInstance(c);
        if (!Prefs.backupOn(c) || Prefs.server(c).isEmpty()) {
            wm.cancelUniqueWork(PERIODIC);
            wm.cancelUniqueWork(NEW_MEDIA);
            wm.cancelUniqueWork(NOW);
            wm.cancelUniqueWork(RETRY);
            return;
        }
        PeriodicWorkRequest p = new PeriodicWorkRequest.Builder(BackupWorker.class, 1, TimeUnit.HOURS)
                .setConstraints(base(c).build())
                .build();
        wm.enqueueUniquePeriodicWork(PERIODIC, ExistingPeriodicWorkPolicy.UPDATE, p);
        watchNew(c, ExistingWorkPolicy.REPLACE);
    }

    /** Runs a backup when photos or videos are added. */
    static void watchNew(Context c, ExistingWorkPolicy policy) {
        Constraints cons = base(c)
                .addContentUriTrigger(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true)
                .addContentUriTrigger(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true)
                .setTriggerContentUpdateDelay(20, TimeUnit.SECONDS)
                .setTriggerContentMaxDelay(2, TimeUnit.MINUTES)
                .build();
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(BackupWorker.class)
                .setConstraints(cons)
                .addTag(TAG_NEW)
                .build();
        WorkManager.getInstance(c).enqueueUniqueWork(NEW_MEDIA, policy, w);
    }

    static void now(Context c) {
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(BackupWorker.class)
                .setConstraints(base(c).build())
                .setExpedited(OutOfQuotaPolicy.RUN_AS_NON_EXPEDITED_WORK_REQUEST)
                .build();
        WorkManager.getInstance(c).enqueueUniqueWork(NOW, ExistingWorkPolicy.REPLACE, w);
    }

    /**
     * The server could not be reached: try again when there is a network,
     * then with growing pauses (30 s, 1 min, 2 min ... up to a few hours).
     */
    static void retryLater(Context c) {
        OneTimeWorkRequest w = new OneTimeWorkRequest.Builder(BackupWorker.class)
                .setConstraints(base(c).build())
                .setBackoffCriteria(androidx.work.BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .setInitialDelay(30, TimeUnit.SECONDS)
                .addTag(TAG_RETRY)
                .build();
        WorkManager.getInstance(c).enqueueUniqueWork(RETRY, ExistingWorkPolicy.KEEP, w);
    }
}
