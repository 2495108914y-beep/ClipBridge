package app.clipbridge;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Ordinary, non-direct-boot start. Pausing sync or opting out prevents it. */
public final class BootReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context,Intent intent) {
        if(!Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction())
                || !Preferences.get(context,Preferences.BOOT)
                || !Preferences.get(context,Preferences.RUN)
                || !SyncService.notificationsOK(context)) return;
        try { context.startForegroundService(new Intent(context,SyncService.class)); }
        catch(RuntimeException ignored) { /* OEMs may require the user to open the app first. */ }
    }
}
