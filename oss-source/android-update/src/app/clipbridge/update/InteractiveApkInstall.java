package app.clipbridge.update;

import android.app.Activity;
import android.app.KeyguardManager;
import android.app.PendingIntent;
import android.app.admin.DevicePolicyManager;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.ActivityInfo;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.content.pm.Signature;
import android.net.Uri;
import android.os.Build;
import android.os.Looper;
import android.provider.Settings;

import java.io.*;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.EnumSet;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;

/**
 * Clips' optional self-update installer, separate from networking and release
 * verification. Every install has two explicit foreground steps: stage this
 * verified build, then open the OS confirmation when PackageInstaller asks.
 * The user, not this app, approves inside the Android installer dialog.
 */
public final class InteractiveApkInstall {
    public static final String OWN_PACKAGE="app.clipbridge";
    private static final String DIR="clipbridge-updates";
    static final String RESULT_ACTION="app.clipbridge.update.INSTALL_RESULT";
    // Some PackageInstallerActivity versions require this platform path;
    // others send only the session ID.
    private static final String RESOLVED_BASE_PATH="android.content.pm.extra.RESOLVED_BASE_PATH";
    private static final long APK_MAX=64L<<20;
    private static final int ABSENT=-1, UNKNOWN_STATUS=Integer.MIN_VALUE;
    private static final Object LOCK=new Object();
    private static final ScheduledExecutorService IO=Executors.newSingleThreadScheduledExecutor(r->{
        Thread t=new Thread(r,"ClipBridge install"); t.setDaemon(true); return t;
    });
    private static final SecureRandom RNG=new SecureRandom();
    private static Job current;
    private static State state=new State(Phase.IDLE,0,UNKNOWN_STATUS);

    public enum Phase {
        IDLE, NEED_SOURCE_APPROVAL, PREPARING, WAITING_FOR_ANDROID, READY_FOR_CONFIRMATION,
        ANDROID_CONFIRMATION_OPEN, PREVIOUS_ATTEMPT, SUCCESS, CANCELLED, FAILED
    }
    public static final class State {
        public final Phase phase;
        public final long build;
        /** Only for local diagnostics; UNKNOWN_STATUS if no OS result. */
        public final int platformStatus;
        private State(Phase p,long b,int s) { phase=p; build=b; platformStatus=s; }
    }
    private static final class Job {
        final Context app;
        final ClipBridgeUpdate.Manifest manifest;
        final File artifact;
        final Uri callback;
        int id=ABSENT;
        PendingIntent sender;
        Intent confirm;
        Job(Context app,ClipBridgeUpdate.Manifest manifest,File artifact) {
            this.app=app; this.manifest=manifest; this.artifact=artifact;
            byte[] random=new byte[24]; RNG.nextBytes(random);
            callback=Uri.parse("clipbridge-install://result/"+android.util.Base64.encodeToString(random,
                android.util.Base64.URL_SAFE|android.util.Base64.NO_WRAP|android.util.Base64.NO_PADDING));
        }
    }
    private InteractiveApkInstall() {}

    /** Current process-local state. Nothing here launches an activity. */
    public static State state() { synchronized(LOCK) { return state; } }

    /** Only app-private per-release staging. Pass this to Source.stage(manifest,directory). */
    public static File stagingDirectory(Context context) throws IOException {
        if(!OWN_PACKAGE.equals(context.getPackageName())) throw new IOException("Wrong application");
        File cache=context.getCacheDir();
        if(cache==null) throw new IOException("No private update cache");
        File dir=new File(cache.getCanonicalFile(),DIR);
        if(!dir.mkdir() && !Files.isDirectory(dir.toPath(),LinkOption.NOFOLLOW_LINKS))
            throw new IOException("Cannot create private update cache");
        if(!dir.equals(dir.getCanonicalFile())) throw new IOException("Unexpected update cache location");
        return dir;
    }
    private static File validArtifact(Context app,File file) throws IOException {
        File dir=stagingDirectory(app);
        if(file==null) throw new IOException("Missing verified APK");
        File normalized=file.getCanonicalFile();
        if(!normalized.equals(file.getAbsoluteFile()) || !dir.equals(normalized.getParentFile()) ||
           !normalized.getName().startsWith(".clipbridge-update-") || !normalized.getName().endsWith(".verified") ||
           !Files.isRegularFile(normalized.toPath(),LinkOption.NOFOLLOW_LINKS)) {
            throw new IOException("Update artifact is not an app-private verified stage");
        }
        return normalized;
    }
    private static boolean stillFresh(ClipBridgeUpdate.Manifest m) {
        long now=System.currentTimeMillis()/1000;
        return m!=null && "android".equals(m.target) && m.build>0 && m.size>0 &&
            m.size<=APK_MAX && now>=m.published-300 && now<m.expires;
    }
    private static int signFlag() {
        return Build.VERSION.SDK_INT>=28?PackageManager.GET_SIGNING_CERTIFICATES:PackageManager.GET_SIGNATURES;
    }
    private static long version(PackageInfo info) {
        return Build.VERSION.SDK_INT>=28?info.getLongVersionCode():info.versionCode;
    }
    public static long installedCode(Context app) throws PackageManager.NameNotFoundException {
        return version(app.getPackageManager().getPackageInfo(OWN_PACKAGE,0));
    }
    private static Signature[] currentSigners(PackageInfo info) {
        if(Build.VERSION.SDK_INT>=28) {
            return info.signingInfo==null?null:info.signingInfo.getApkContentsSigners();
        }
        return info.signatures;
    }
    private static boolean sameSingleSigner(PackageInfo old,PackageInfo candidate) {
        Signature[] left=currentSigners(old), right=currentSigners(candidate);
        return left!=null && right!=null && left.length==1 && right.length==1 &&
            left[0]!=null && right[0]!=null &&
            MessageDigest.isEqual(left[0].toByteArray(),right[0].toByteArray());
    }
    private static void verifyAndroidIdentity(Context app,File snapshot,ClipBridgeUpdate.Manifest m) throws Exception {
        PackageManager pm=app.getPackageManager();
        PackageInfo installed=pm.getPackageInfo(OWN_PACKAGE,signFlag());
        PackageInfo candidate=pm.getPackageArchiveInfo(snapshot.getAbsolutePath(),signFlag());
        if(candidate==null || !OWN_PACKAGE.equals(candidate.packageName) ||
           (candidate.splitNames!=null && candidate.splitNames.length!=0) ||
           version(candidate)!=m.build || version(candidate)<=version(installed) ||
           !m.version.equals(candidate.versionName) || !sameSingleSigner(installed,candidate)) {
            throw new IOException("Update package, version or APK signing certificate mismatch");
        }
    }
    private static boolean ordinaryInstaller(Context app) {
        DevicePolicyManager policy=app.getSystemService(DevicePolicyManager.class);
        return policy!=null && !policy.isDeviceOwnerApp(OWN_PACKAGE) && !policy.isProfileOwnerApp(OWN_PACKAGE) &&
            app.checkSelfPermission("android.permission.INSTALL_PACKAGES")!=PackageManager.PERMISSION_GRANTED &&
            app.checkSelfPermission("android.permission.INSTALL_PACKAGE_UPDATES")!=PackageManager.PERMISSION_GRANTED;
    }
    private static boolean focused(Activity activity) {
        if(Looper.myLooper()!=Looper.getMainLooper() || activity==null ||
            !OWN_PACKAGE.equals(activity.getPackageName()) || activity.isFinishing() ||
            activity.isDestroyed() || !activity.hasWindowFocus()) return false;
        KeyguardManager kg=activity.getSystemService(KeyguardManager.class);
        return kg!=null && !kg.isDeviceLocked() && !kg.isKeyguardLocked();
    }

    /**
     * Optional explicit settings button, after explaining why Android asks.
     * It only opens this app's Android settings page, never changes it.
     */
    public static boolean openSourceApprovalSettings(Activity screen) {
        if(!focused(screen) || screen.getPackageManager().canRequestPackageInstalls()) return false;
        Intent i=new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,Uri.parse("package:"+OWN_PACKAGE));
        try { screen.startActivity(i); return true; }
        catch(RuntimeException ignored) { return false; }
    }
    private static SharedPreferences journal(Context app) {
        return app.getSharedPreferences("interactive-apk-install-v1",Context.MODE_PRIVATE);
    }

    /**
     * Call only on an explicit foreground Install click, with a Manifest
     * from the production key-pinned verifier and its exact verified File.
     * PREPARING means accepted to a single worker, not installed.
     */
    public static boolean begin(Activity screen,ClipBridgeUpdate.Manifest manifest,File verifiedFile) {
        if(!focused(screen) || !stillFresh(manifest)) return false;
        Context app=screen.getApplicationContext();
        synchronized(LOCK) {
            if(current!=null) return false;
            if(!ordinaryInstaller(app)) {
                state=new State(Phase.FAILED,manifest.build,UNKNOWN_STATUS);
                return false;
            }
            if(!app.getPackageManager().canRequestPackageInstalls()) {
                state=new State(Phase.NEED_SOURCE_APPROVAL,manifest.build,UNKNOWN_STATUS);
                return false;
            }
            if(journal(app).getInt("session",ABSENT)!=ABSENT) {
                state=new State(Phase.PREVIOUS_ATTEMPT,manifest.build,UNKNOWN_STATUS);
                return false;
            }
            Job job=new Job(app,manifest,verifiedFile);
            current=job; state=new State(Phase.PREPARING,manifest.build,UNKNOWN_STATUS);
            IO.execute(()->prepare(job));
            return true;
        }
    }

    /** Exact signed bounds/hash while streaming the same bytes into dest. */
    private static void copyVerified(File source,OutputStream dest,ClipBridgeUpdate.Manifest m) throws Exception {
        long total=0;
        MessageDigest md=MessageDigest.getInstance("SHA-256");
        byte[] bytes=new byte[32768];
        try(InputStream in=Files.newInputStream(source.toPath(),LinkOption.NOFOLLOW_LINKS)) {
            while(total<=m.size) {
                int n=in.read(bytes,0,(int)Math.min(bytes.length,m.size+1-total));
                if(n<0) break;
                if(n==0 || n>m.size-total) throw new IOException("Unexpected APK length");
                total+=n; md.update(bytes,0,n); dest.write(bytes,0,n);
            }
        }
        if(total!=m.size || !MessageDigest.isEqual(md.digest(),ClipBridgeUpdate.unhex(m.hashHex())))
            throw new IOException("Verified APK changed");
    }
    private static void prepare(Job job) {
        Context app=job.app;
        File candidate=null, snapshot=null;
        int id=ABSENT;
        boolean committed=false;
        PackageInstaller installer=app.getPackageManager().getPackageInstaller();
        try {
            candidate=validArtifact(app,job.artifact);
            if(!stillFresh(job.manifest) || candidate.length()!=job.manifest.size || !ordinaryInstaller(app) ||
               !app.getPackageManager().canRequestPackageInstalls()) throw new IOException("Update not currently allowed");
            File cache=stagingDirectory(app);
            if(cache.getUsableSpace()<2*job.manifest.size+(32L<<20)) throw new IOException("Insufficient private staging space");
            snapshot=File.createTempFile(".install-snapshot-",".apk",cache);
            // Snapshot into an app-private .apk with exact signed bytes
            // before asking Android to parse package identity/signatures.
            try(FileOutputStream copy=new FileOutputStream(snapshot)) {
                copyVerified(candidate,copy,job.manifest);
                copy.getFD().sync();
            }
            verifyAndroidIdentity(app,snapshot,job.manifest);
            synchronized(LOCK) {
                if(current!=job) return;
            }
            PackageInstaller.SessionParams p=new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
            p.setAppPackageName(OWN_PACKAGE); p.setSize(job.manifest.size);
            if(Build.VERSION.SDK_INT>=31) p.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_REQUIRED);
            if(Build.VERSION.SDK_INT>=33) p.setPackageSource(PackageInstaller.PACKAGE_SOURCE_DOWNLOADED_FILE);
            id=installer.createSession(p);
            synchronized(LOCK) {
                if(current!=job) return;
                job.id=id;
            }
            if(!journal(app).edit().putInt("session",id).putLong("build",job.manifest.build).commit())
                throw new IOException("Cannot track installation session");
            try(PackageInstaller.Session session=installer.openSession(id)) {
                try(OutputStream out=session.openWrite("base.apk",0,job.manifest.size)) {
                    // Rehash bytes written into the installer itself.
                    copyVerified(snapshot,out,job.manifest);
                    session.fsync(out);
                }
                if(!stillFresh(job.manifest) || installedCode(app)>=job.manifest.build || !ordinaryInstaller(app) ||
                   !app.getPackageManager().canRequestPackageInstalls()) throw new IOException("Update no longer eligible");
                synchronized(LOCK) {
                    if(current!=job) return;
                    Intent cb=new Intent(app,InstallResultReceiver.class).setAction(RESULT_ACTION).setData(job.callback);
                    // targetSdk>=35 requires a mutable installer callback for
                    // fill-in extras. Never export/disclose this capability.
                    int flags=Build.VERSION.SDK_INT>=31?PendingIntent.FLAG_MUTABLE:0;
                    job.sender=PendingIntent.getBroadcast(app,id,cb,flags);
                    state=new State(Phase.WAITING_FOR_ANDROID,job.manifest.build,UNKNOWN_STATUS);
                    session.commit(job.sender.getIntentSender());
                    committed=true;
                }
            }
            IO.schedule(()->timeoutIfUnconfirmed(job),10,TimeUnit.MINUTES);
        } catch(Exception e) {
            complete(job,Phase.FAILED,UNKNOWN_STATUS,true);
        } finally {
            if(!committed && id!=ABSENT) abandon(app,id);
            if(candidate!=null) candidate.delete();
            if(snapshot!=null) snapshot.delete();
        }
    }

    /** Consume the verified pending result only on a second explicit foreground click. */
    public static boolean confirmInAndroid(Activity screen) {
        if(!focused(screen)) return false;
        synchronized(LOCK) {
            Job job=current;
            if(job==null || state.phase!=Phase.READY_FOR_CONFIRMATION || job.confirm==null) return false;
            if(!stillFresh(job.manifest) || !ordinaryInstaller(job.app) || !job.app.getPackageManager().canRequestPackageInstalls()) {
                complete(job,Phase.FAILED,UNKNOWN_STATUS,true); return false;
            }
            try {
                // Resolve the limited, explicit target again for the current OS
                // state; pass only the ID and optional system stage path.
                // Never forward arbitrary extras, flags, data or ClipData.
                Intent clean=installerPrompt(job,job.confirm);
                if(clean==null) { complete(job,Phase.FAILED,UNKNOWN_STATUS,true); return false; }
                screen.startActivity(clean);
                job.confirm=null;
                state=new State(Phase.ANDROID_CONFIRMATION_OPEN,job.manifest.build,UNKNOWN_STATUS);
                return true;
            } catch(RuntimeException ignored) {
                complete(job,Phase.FAILED,UNKNOWN_STATUS,true); return false;
            }
        }
    }
    private static Intent installerPrompt(Job job,Intent nested) {
        if(nested==null || !InstallPromptPath.allowedAction(nested.getAction(),Build.VERSION.SDK_INT) ||
           nested.getIntExtra(PackageInstaller.EXTRA_SESSION_ID,ABSENT)!=job.id) return null;
        ComponentName component=nested.getComponent();
        String pkg=component==null?nested.getPackage():component.getPackageName();
        if(pkg==null || OWN_PACKAGE.equals(pkg) || (nested.getPackage()!=null && !pkg.equals(nested.getPackage()))) return null;
        Intent clean=new Intent(nested.getAction()).setPackage(pkg)
            .putExtra(PackageInstaller.EXTRA_SESSION_ID,job.id);
        if(nested.hasExtra(RESOLVED_BASE_PATH)) {
            String path=nested.getStringExtra(RESOLVED_BASE_PATH);
            if(!InstallPromptPath.allowed(path,job.id)) return null;
            clean.putExtra(RESOLVED_BASE_PATH,path);
        }
        if(component!=null) clean.setComponent(component);
        ResolveInfo resolved=job.app.getPackageManager().resolveActivity(clean,PackageManager.MATCH_SYSTEM_ONLY);
        ActivityInfo a=resolved==null?null:resolved.activityInfo;
        if(a==null || !a.exported || !pkg.equals(a.packageName) || a.applicationInfo==null ||
           (a.applicationInfo.flags&(ApplicationInfo.FLAG_SYSTEM|ApplicationInfo.FLAG_UPDATED_SYSTEM_APP))==0 ||
           (component!=null && !component.getClassName().equals(a.name))) return null;
        return clean.setComponent(new ComponentName(a.packageName,a.name));
    }
    @SuppressWarnings("deprecation")
    private static Intent nestedIntent(Intent outer) {
        if(Build.VERSION.SDK_INT>=33) return outer.getParcelableExtra(Intent.EXTRA_INTENT,Intent.class);
        return outer.getParcelableExtra(Intent.EXTRA_INTENT);
    }

    /** Private receiver dispatch; does not launch activities or change settings. */
    static void receiveResult(Context context,Intent result) {
        if(result==null || !OWN_PACKAGE.equals(context.getPackageName()) || !RESULT_ACTION.equals(result.getAction())) return;
        synchronized(LOCK) {
            Job job=current;
            if(job==null || job.id==ABSENT || !job.callback.equals(result.getData()) ||
               result.getIntExtra(PackageInstaller.EXTRA_SESSION_ID,ABSENT)!=job.id) return;
            if(!EnumSet.of(Phase.WAITING_FOR_ANDROID,Phase.READY_FOR_CONFIRMATION,Phase.ANDROID_CONFIRMATION_OPEN).contains(state.phase)) return;
            String packageExtra=result.getStringExtra(PackageInstaller.EXTRA_PACKAGE_NAME);
            if(packageExtra!=null && !OWN_PACKAGE.equals(packageExtra)) return;
            int code=result.getIntExtra(PackageInstaller.EXTRA_STATUS,UNKNOWN_STATUS);
            if(code==PackageInstaller.STATUS_PENDING_USER_ACTION) {
                if(state.phase==Phase.ANDROID_CONFIRMATION_OPEN) return;
                Intent prompt;
                try { prompt=installerPrompt(job,nestedIntent(result)); }
                catch(RuntimeException malformed) { prompt=null; }
                if(prompt==null) { complete(job,Phase.FAILED,code,true); return; }
                job.confirm=prompt;
                state=new State(Phase.READY_FOR_CONFIRMATION,job.manifest.build,code);
            } else if(code==PackageInstaller.STATUS_SUCCESS) {
                // User confirmation is always mandatory for this path.
                Phase done=state.phase==Phase.ANDROID_CONFIRMATION_OPEN?Phase.SUCCESS:Phase.FAILED;
                complete(job,done,code,false);
            } else if(code>=PackageInstaller.STATUS_FAILURE) {
                complete(job,code==PackageInstaller.STATUS_FAILURE_ABORTED?Phase.CANCELLED:Phase.FAILED,code,false);
            }
        }
    }
    private static void timeoutIfUnconfirmed(Job job) {
        synchronized(LOCK) {
            if(current==job && (state.phase==Phase.WAITING_FOR_ANDROID || state.phase==Phase.READY_FOR_CONFIRMATION)) {
                complete(job,Phase.CANCELLED,UNKNOWN_STATUS,true);
            }
        }
    }

    /** A foreground cancel only discards an app-held, not-yet-confirmed session. */
    public static boolean cancel(Activity screen) {
        if(!focused(screen)) return false;
        synchronized(LOCK) {
            if(current==null || state.phase==Phase.ANDROID_CONFIRMATION_OPEN) return false;
            complete(current,Phase.CANCELLED,UNKNOWN_STATUS,true);
            return true;
        }
    }
    private static boolean abandon(Context app,int id) {
        try {
            PackageInstaller pi=app.getPackageManager().getPackageInstaller();
            PackageInstaller.SessionInfo info=pi.getSessionInfo(id);
            if(info==null) return true;
            if(!OWN_PACKAGE.equals(info.getInstallerPackageName()) || !OWN_PACKAGE.equals(info.getAppPackageName())) return false;
            pi.abandonSession(id);
            return true;
        } catch(RuntimeException ignored) { return false; }
    }
    private static void forget(Context app,int id) {
        SharedPreferences prefs=journal(app);
        if(prefs.getInt("session",ABSENT)==id) prefs.edit().remove("session").remove("build").commit();
    }
    private static void complete(Job job,Phase phase,int platformStatus,boolean abort) {
        synchronized(LOCK) {
            if(current!=job) return;
            int id=job.id;
            current=null; job.confirm=null;
            if(job.sender!=null) job.sender.cancel();
            state=new State(phase,job.manifest.build,platformStatus);
            if(id!=ABSENT) IO.execute(()->{
                if(!abort || abandon(job.app,id)) forget(job.app,id);
            });
        }
    }

    /**
     * Run off UI thread after a cold start / return from the OS dialog.
     * It never launches or resumes an install.
     */
    public static void reconcile(Context app) {
        if(!OWN_PACKAGE.equals(app.getPackageName())) return;
        synchronized(LOCK) {
            try {
                PackageInstaller manager=app.getPackageManager().getPackageInstaller();
                if(current!=null) {
                    Job job=current;
                    if(state.phase==Phase.ANDROID_CONFIRMATION_OPEN && manager.getSessionInfo(job.id)==null) {
                        // A missing final callback is not success. Accept only
                        // if the OS reports the exact intended build installed.
                        boolean installed=installedCode(app)==job.manifest.build;
                        complete(job,installed?Phase.SUCCESS:Phase.FAILED,UNKNOWN_STATUS,false);
                    }
                    return;
                }
                int id=journal(app).getInt("session",ABSENT);
                if(id==ABSENT) return;
                if(manager.getSessionInfo(id)==null) forget(app,id);
                else state=new State(Phase.PREVIOUS_ATTEMPT,journal(app).getLong("build",0),UNKNOWN_STATUS);
            } catch(Exception ignored) {}
        }
    }
    /**
     * Optional explicit discard after activity/process loss. Do not call
     * while the user is in the Android installation confirmation flow.
     */
    public static boolean discardPrevious(Activity screen) {
        if(!focused(screen)) return false;
        Context app=screen.getApplicationContext();
        synchronized(LOCK) {
            if(current!=null) return false;
            int id=journal(app).getInt("session",ABSENT);
            if(id==ABSENT) return false;
            IO.execute(()->{
                boolean ok=abandon(app,id);
                if(ok) forget(app,id);
                synchronized(LOCK) {
                    if(current==null) state=new State(ok?Phase.CANCELLED:Phase.FAILED,0,UNKNOWN_STATUS);
                }
            });
            return true;
        }
    }
}
