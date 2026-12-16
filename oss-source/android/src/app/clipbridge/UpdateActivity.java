package app.clipbridge;

import android.app.Activity;
import android.app.AlertDialog;
import android.text.InputType;
import android.text.InputFilter;
import android.content.Context;
import android.content.Intent;
import android.os.*;
import android.view.*;
import android.widget.*;
import java.io.*;
import java.util.concurrent.*;
import app.clipbridge.update.ClipBridgeUpdate;
import app.clipbridge.update.InteractiveApkInstall;
import static app.clipbridge.Ui.*;

/** Checks only from the private Settings screen. Every network/install step is user initiated. */
public final class UpdateActivity extends Activity {
    private static boolean openCheck;
    static void openFromSettings(Activity host) { open(host,true); }
    static void openSourceSettings(Activity host) { open(host,false); }
    private static void open(Activity host,boolean check) {
        openCheck=check;  // Process-only authorization only from the "check" button.
        try { host.startActivity(new Intent(host,UpdateActivity.class)); }
        catch(RuntimeException denied) { openCheck=false; }
    }
    private static final ExecutorService WORK=new ThreadPoolExecutor(1,1,0L,TimeUnit.SECONDS,
        new ArrayBlockingQueue<Runnable>(2),r->new Thread(r,"ClipBridgeUpdate"));
    private final Handler ui=new Handler(Looper.getMainLooper());
    private Ui u;
    private TextView title,details,primary,secondary,sourceInfo,mirrorEdit,officialChoice,mirrorChoice;
    private ProgressBar progress;
    private Runnable primaryAction,secondaryAction;
    private Future<?> task;
    private int generation;
    private boolean busy,available=true;
    private boolean resumed, startedInstall, openingInstallSettings;
    private String version="",status="点击下方按钮，检查可信发布源。";
    private ClipBridgeUpdate.Manifest offer;
    private ClipBridgeUpdate.RoutedSource activeRoute;
    private ClipBridgeUpdate.Candidate activeCandidate;
    private String checkedMirror="";
    private File verified;
    private InteractiveApkInstall.Phase previousPhase;
    private final Runnable monitor=new Runnable(){
        @Override public void run(){
            if(!resumed || isFinishing())return;
            InteractiveApkInstall.Phase phase=InteractiveApkInstall.state().phase;
            if(previousPhase!=phase) {
                previousPhase=phase;
                if(startedInstall && phase==InteractiveApkInstall.Phase.FAILED) {
                    status="未安装：Android 拒绝了更新，或安装包身份校验未通过。请重新检查。";
                    offer=null;startedInstall=false;
                } else if(startedInstall && phase==InteractiveApkInstall.Phase.CANCELLED) {
                    status="安装已取消。";offer=null;startedInstall=false;
                } else if(phase==InteractiveApkInstall.Phase.SUCCESS) {
                    try {
                        if(InteractiveApkInstall.installedCode(UpdateActivity.this)>=InteractiveApkInstall.state().build)
                            status="新版本已安装。";
                    } catch(Exception ignored){}
                    offer=null;startedInstall=false;
                }
                draw();
            }
            ui.postDelayed(this,400L);
        }
    };

    @Override protected void onCreate(Bundle state){
        super.onCreate(state);
        u=new Ui(this);
        ScrollView screen=new ScrollView(this);screen.setFillViewport(true);screen.setVerticalScrollBarEnabled(false);
        FrameLayout center=new FrameLayout(this);
        LinearLayout page=u.col();page.setPadding(u.dp(22),u.dp(22),u.dp(22),u.dp(24));
        int width=Math.min(getResources().getDisplayMetrics().widthPixels,u.dp(610));
        center.addView(page,new FrameLayout.LayoutParams(width,-2,Gravity.TOP|Gravity.CENTER_HORIZONTAL));
        screen.addView(center);Ui.safeScreen(this,screen);
        LinearLayout heading=u.row();
        TextView back=u.button("‹ 返回",false,this::finish); back.setPadding(u.dp(14),0,u.dp(14),0); back.setMinHeight(u.dp(43));
        heading.addView(back);u.flex(heading,u.label("软件更新",24,WHITE,true),14);u.add(page,heading,0);
        try {version=getPackageManager().getPackageInfo(getPackageName(),0).versionName;}
        catch(Exception ignored){version="未知";}
        u.add(page,u.label("当前版本 "+version+"  ·  稳定版",13,SOFT,false),18);
        LinearLayout panel=u.card();title=u.label("检查更新",21,WHITE,true);u.add(panel,title,0);
        details=u.label("",14,SOFT,false);u.add(panel,details,10);
        progress=new ProgressBar(this,null,android.R.attr.progressBarStyleHorizontal);
        progress.setIndeterminate(true);u.add(panel,progress,12);
        primary=u.button("",true,()->{if(primaryAction!=null)primaryAction.run();});u.add(panel,primary,14);
        secondary=u.button("",false,()->{if(secondaryAction!=null)secondaryAction.run();});u.add(panel,secondary,8);
        u.add(page,panel,14);
        LinearLayout sources=u.card();
        u.add(sources,u.label("更新来源",18,WHITE,true),0);
        sourceInfo=u.label("",13,SOFT,false);u.add(sources,sourceInfo,8);
        LinearLayout modes=u.row();
        officialChoice=u.button("官方直连",false,()->chooseSource(false));
        mirrorChoice=u.button("优先镜像",false,()->chooseSource(true));
        u.flex(modes,officialChoice,0);u.flex(modes,mirrorChoice,8);u.add(sources,modes,12);
        mirrorEdit=u.button("设置 HTTPS 镜像",false,this::configureMirror);u.add(sources,mirrorEdit,8);
        u.add(page,sources,12);
        u.add(page,u.label("仅手动检查。安装前会校验发布签名、下载内容和 Android 安装包签名，并由系统再次确认。",12,SOFT,false),19);
        boolean tapped=openCheck;openCheck=false;
        if(state==null && tapped) check();else draw(); // No implicit check on OS/task restoration.
    }
    @Override public void onResume(){
        super.onResume();resumed=true;
        if(openingInstallSettings) {
            openingInstallSettings=false;
            status=getPackageManager().canRequestPackageInstalls()?"系统已授权此来源，可以再次点「安装更新」。":"系统未授权此来源。也可取消并保留当前版本。";
        }
        if(InteractiveApkInstall.state().phase==InteractiveApkInstall.Phase.ANDROID_CONFIRMATION_OPEN) {
            Context app=getApplicationContext();
            try { WORK.execute(()->InteractiveApkInstall.reconcile(app)); } catch(RejectedExecutionException ignored){}
        }
        draw();monitor.run();
    }
    @Override public void onPause(){resumed=false;ui.removeCallbacks(monitor);super.onPause();}
    @Override public void onDestroy(){
        cancelWork(false);ui.removeCallbacks(monitor);
        // Do not discard a worker's delayed cleanup callback. A generation
        // mismatch makes it delete its private candidate instead of displaying it.
        super.onDestroy();
    }
    private boolean isInstallFlow(InteractiveApkInstall.Phase phase) {
        return phase==InteractiveApkInstall.Phase.PREPARING || phase==InteractiveApkInstall.Phase.WAITING_FOR_ANDROID ||
               phase==InteractiveApkInstall.Phase.READY_FOR_CONFIRMATION || phase==InteractiveApkInstall.Phase.ANDROID_CONFIRMATION_OPEN;
    }
    private void draw() {
        if(title==null)return;
        InteractiveApkInstall.State install=InteractiveApkInstall.state();
        String heading="检查更新",text=status,next=null,extra=null;
        Runnable action=null,other=null;
        boolean spinning=busy;
        switch(install.phase){
            case PREPARING:case WAITING_FOR_ANDROID:
                heading="准备系统安装";text="正在复核安装包身份，尚未安装。";spinning=true;
                extra="取消这次安装";other=this::cancelInstaller;break;
            case READY_FOR_CONFIRMATION:
                heading="等待 Android 确认";text="已复核安装包。请打开 Android 安装窗口，并在系统中确认是否更新。";
                next="打开系统安装确认";action=()->{
                    if(!InteractiveApkInstall.confirmInAndroid(this)) note("未能打开系统确认，请稍后重试");
                    draw();
                };
                extra="取消这次安装";other=this::cancelInstaller;break;
            case ANDROID_CONFIRMATION_OPEN:
                heading="等待系统返回";text="请在 Android 安装窗口中确认或取消。";
                break;
            case PREVIOUS_ATTEMPT:
                heading="有未完成的安装";text="检查是否有系统安装窗口。确认不再继续后，可清理旧的安装请求，再重新检查更新。";
                next="清理旧请求";action=()->{
                    if(!InteractiveApkInstall.discardPrevious(this))note("暂不能清理");
                    draw();
                };
                break;
            default:
                if(busy){heading=offer==null?"正在检查":"正在下载并校验";extra="取消";other=()->cancelWork(true);}
                else if(verified!=null && offer!=null){
                    heading="更新包已校验";
                    if(!getPackageManager().canRequestPackageInstalls() &&
                       install.phase==InteractiveApkInstall.Phase.NEED_SOURCE_APPROVAL) {
                        next="打开系统授权";
                        action=()->{
                            openingInstallSettings=InteractiveApkInstall.openSourceApprovalSettings(this);
                            if(!openingInstallSettings)note("请在系统设置中检查此来源的安装授权");
                        };
                    }else{next="安装更新";action=this::beginInstall;}
                    extra="放弃已下载更新";other=()->cancelWork(true);
                } else if(offer!=null){
                    heading="有新版本";next="下载并校验";action=this::download;
                    extra="重新检查";other=this::check;
                } else if(available) {next="检查更新";action=this::check;}
                break;
        }
        title.setText(heading);details.setText(text);
        progress.setVisibility(spinning?View.VISIBLE:View.GONE);
        primaryAction=action;secondaryAction=other;
        primary.setVisibility(action==null?View.GONE:View.VISIBLE);primary.setText(next);
        secondary.setVisibility(other==null?View.GONE:View.VISIBLE);secondary.setText(extra);
        UpdateMirrorSettings route=UpdateMirrorSettings.read(this);
        sourceInfo.setText((route.prefer?"当前优先已保存来源":"当前直接访问官方发布源")+
            (route.base.isEmpty()?"\n未设置镜像。可预填常用地址或手动输入。":"\n已保存来源："+describeMirror(route.base))+
            "\n备用来源共用官方验签密钥，不更改签名要求。");
        boolean canSet=available && !isInstallFlow(install.phase);
        officialChoice.setEnabled(canSet);officialChoice.setAlpha(canSet?1f:.45f);
        mirrorChoice.setEnabled(canSet && !route.base.isEmpty());
        mirrorChoice.setAlpha(canSet && !route.base.isEmpty()?1f:.45f);
        mirrorEdit.setEnabled(canSet);mirrorEdit.setAlpha(canSet?1f:.45f);
    }
    private void configureMirror(){
        if(isInstallFlow(InteractiveApkInstall.state().phase))return;
        final UpdateConfiguration trust;
        try { trust=UpdateConfiguration.load(this); }
        catch(Exception e) {note("内置发布验证配置无效，不能启用镜像");return;}
        if(trust==null){note("先配置官方发布源与发布公钥，才能使用镜像");return;}
        UpdateMirrorSettings current=UpdateMirrorSettings.read(this);
        EditText field=new EditText(this);
        field.setSingleLine(true);field.setInputType(InputType.TYPE_CLASS_TEXT|InputType.TYPE_TEXT_VARIATION_URI);
        field.setHint("https://域名/静态目录");field.setText(current.base);field.setTextSize(14);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(384)});
        field.setSaveEnabled(false);field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        ScrollView scroller=new ScrollView(this);
        LinearLayout wrap=u.col();wrap.setPadding(u.dp(22),u.dp(5),u.dp(22),u.dp(6));scroller.addView(wrap);
        TextView prefillHelp=u.label("常用地址 · 只预填，不发起请求",12,SOFT,true);u.add(wrap,prefillHelp,0);
        for(ClipBridgeUpdate.MirrorPreset preset:ClipBridgeUpdate.mirrorPresets()) {
            TextView option=u.button(preset.label,false,()->{
                field.setText(preset.base);
                field.setSelection(field.length());
                prefillHelp.setText(preset.thirdParty?
                    "已预填第三方转发。尚未保存，也没有联网。":
                    "已预填 GitHub 官方备用。尚未保存，也没有联网。");
            });
            u.add(wrap,option,7);
        }
        u.add(wrap,u.label("固定 HTTPS 地址（可自定义）",12,SOFT,true),11);
        u.add(wrap,field,4);
        AlertDialog dialog=new AlertDialog.Builder(this).setTitle("设置 HTTPS 镜像")
            .setMessage("点击常用地址只会填入下方。第三方镜像可看到请求和设备 IP，发布公钥不会替换。保存后再选「优先镜像」。")
            .setView(scroller).setPositiveButton("保存",null).setNegativeButton("取消",null)
            .setNeutralButton("清除镜像",(d,w)->storeRoute("",false)).create();
        dialog.setOnShowListener(ignored->dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v->{
            final String endpoint;
            try {endpoint=trust.validateMirror(field.getText().toString());}
            catch(Exception bad){field.setError("请选择预设，或填 HTTPS 静态地址（不带账号或查询参数）");return;}
            storeRoute(endpoint,current.prefer);
            dialog.dismiss();
        }));
        dialog.show();
    }
    private void chooseSource(boolean prefer){
        UpdateMirrorSettings current=UpdateMirrorSettings.read(this);
        if(prefer==current.prefer || (prefer && current.base.isEmpty()))return;
        storeRoute(current.base,prefer);
    }
    private void storeRoute(String base,boolean prefer){
        if(isInstallFlow(InteractiveApkInstall.state().phase))return;
        if(!UpdateMirrorSettings.write(this,base,prefer)){note("未能保存更新来源");return;}
        cancelWork(false);
        status="已保存更新来源。点「检查更新」后才会联网。";
        draw();
    }
    private static String describeMirror(String base){
        for(ClipBridgeUpdate.MirrorPreset p:ClipBridgeUpdate.mirrorPresets())
            if(p.base.equals(base))return p.label;
        return base;
    }
    private static String sourceLabel(String route,String mirrorBase){
        return "mirror".equals(route)?describeMirror(mirrorBase):"官方发布源";
    }
    private boolean fresh(int id) {return id==generation && !isFinishing() && !isDestroyed();}
    private void check(){
        if(busy || isInstallFlow(InteractiveApkInstall.state().phase)) { draw();return; }
        final UpdateMirrorSettings settings=UpdateMirrorSettings.read(this);
        clearStage();offer=null;activeCandidate=null;activeRoute=null;checkedMirror="";
        status=settings.prefer?"正在通过 HTTPS 镜像检查。仅网络不可达时尝试官方源。":"正在从官方发布源检查发布签名和版本。";
        busy=true;draw();
        final int id=++generation;
        final Context app=getApplicationContext();
        submit(()->{
            try {
                InteractiveApkInstall.reconcile(app);
                if(InteractiveApkInstall.state().phase==InteractiveApkInstall.Phase.PREVIOUS_ATTEMPT) {
                    ui.post(()->{if(fresh(id)){busy=false;draw();}});
                    return;
                }
                final UpdateConfiguration c;
                try { c=UpdateConfiguration.load(app); }
                catch(Exception invalidSource) {
                    ui.post(()->{
                        if(!fresh(id))return;busy=false;available=false;
                        status="内置发布源或发布公钥无效，未联网。";draw();
                    });return;
                }
                if(c==null) {
                    ui.post(()->{
                        if(!fresh(id))return;busy=false;available=false;
                        status="尚未配置发布源。当前安装包没有可信发布源与发布公钥，未连接网络。";draw();
                    });return;
                }
                long installed=InteractiveApkInstall.installedCode(app);
                ClipBridgeUpdate.RoutedSource route=c.routed(settings.prefer?settings.base:null,settings.prefer);
                ClipBridgeUpdate.Candidate candidate=route.check(installed,c.floor(),System.currentTimeMillis()/1000);
                ClipBridgeUpdate.Manifest m=candidate.manifest;
                if(Thread.currentThread().isInterrupted())return;
                c.record(m); // The same official-key scope for both routes.
                String label=sourceLabel(candidate.source,settings.base)+(settings.prefer && !"mirror".equals(candidate.source)?"（镜像不可达，已回退）":"");
                ui.post(()->{
                    if(!fresh(id))return;
                    busy=false;activeRoute=route;activeCandidate=candidate;checkedMirror=settings.base;offer=m;available=true;
                    status="版本 "+m.version+"  ·  "+android.text.format.Formatter.formatFileSize(app,m.size)+
                        "\n来源："+label+"。已核对发布签名，不会自动下载。";
                    draw();
                });
            } catch(Exception e) {
                final String message=e.getMessage();
                ui.post(()->{
                    if(!fresh(id))return;busy=false;
                    if("Already on this build".equals(message)) status="当前已是发布源的最新版本。";
                    else if(e instanceof ClipBridgeUpdate.TransportFailure) status=settings.prefer?
                        "镜像和官方源暂不可达，请稍后重新检查。":"官方发布源暂不可达，可在下方设置 HTTPS 镜像或稍后重试。";
                    else status="发布核验未完成。请检查设备时间和发布源配置；安全校验失败不会自动换源。";
                    draw();
                });
            }
        });
    }
    private void download(){
        if(busy || activeRoute==null || activeCandidate==null || offer==null || verified!=null)return;
        final ClipBridgeUpdate.Manifest m=offer;
        final ClipBridgeUpdate.RoutedSource route=activeRoute;
        final ClipBridgeUpdate.Candidate candidate=activeCandidate;
        final String mirrorBase=checkedMirror;
        final Context app=getApplicationContext();
        final int id=++generation;
        busy=true;status="正在从 "+sourceLabel(candidate.source,mirrorBase)+" 下载已签名的版本 "+m.version+"。"+
            ("mirror".equals(candidate.source)?"镜像不可用时才尝试官方源。":"");draw();
        submit(()->{
            File file=null;
            try {
                if(InteractiveApkInstall.installedCode(app)>=m.build)throw new IOException("Already installed");
                ClipBridgeUpdate.Staged downloaded=route.stage(candidate,InteractiveApkInstall.stagingDirectory(app));
                file=downloaded.file;
                String label=sourceLabel(downloaded.source,mirrorBase)+(!downloaded.source.equals(candidate.source)?"（镜像不可达，已回退）":"");
                if(Thread.currentThread().isInterrupted()){file.delete();return;}
                final File saved=file;
                ui.post(()->{
                    if(!fresh(id)){saved.delete();return;}
                    verified=saved;busy=false;status="版本 "+m.version+" 已通过大小和 SHA-256 校验。\n来源："+label+"，尚未安装。";draw();
                });
            } catch(Exception e) {
                if(file!=null)file.delete();
                ui.post(()->{
                    if(!fresh(id))return;
                    busy=false;offer=null;activeCandidate=null;activeRoute=null;
                    status=e instanceof ClipBridgeUpdate.TransportFailure?
                        ("mirror".equals(candidate.source)?"镜像和官方下载均暂不可达，请重新检查。":"官方下载暂不可达，请重新检查。"):
                        "下载或安全校验未通过，已停止。不会通过更换来源绕过安全校验。";draw();
                });
            }
        });
    }
    private void beginInstall(){
        if(verified==null || offer==null || !hasWindowFocus())return;
        if(InteractiveApkInstall.begin(this,offer,verified)){
            startedInstall=true;verified=null; // The bridge owns and removes it now.
            status="安装请求已提交给 Android，尚未安装。";
        }else{
            InteractiveApkInstall.Phase result=InteractiveApkInstall.state().phase;
            if(result==InteractiveApkInstall.Phase.NEED_SOURCE_APPROVAL)
                status="Android 需要你亲自允许剪桥从此来源安装更新。返回后可继续确认安装。";
            else if(result!=InteractiveApkInstall.Phase.PREVIOUS_ATTEMPT){
                clearStage();offer=null;status="不能开始安装，可能已过有效期或不符合系统限制。";
            }
        }
        draw();
    }
    private void submit(Runnable job){
        try {task=WORK.submit(job);}
        catch(RejectedExecutionException ignored){busy=false;status="上一次检查还在收尾，请稍后重试。";draw();}
    }
    private void clearStage(){
        if(verified!=null){verified.delete();verified=null;}
    }
    private void cancelWork(boolean show){
        ++generation;
        if(task!=null){task.cancel(true);task=null;}
        clearStage();offer=null;activeCandidate=null;activeRoute=null;checkedMirror="";busy=false;
        if(show){status="已取消。当前版本不会改变。";draw();}
    }
    private void cancelInstaller(){
        if(!InteractiveApkInstall.cancel(this))note("请在 Android 系统安装窗口中取消");
        draw();
    }
    private void note(String s){Toast.makeText(this,s,Toast.LENGTH_SHORT).show();}
}
