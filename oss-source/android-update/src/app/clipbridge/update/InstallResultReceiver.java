package app.clipbridge.update;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Manifest component must remain non-exported and have no intent filters. */
public final class InstallResultReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context,Intent result) {
        InteractiveApkInstall.receiveResult(context,result);
    }
}
