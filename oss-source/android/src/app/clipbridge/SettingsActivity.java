package app.clipbridge;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.text.InputType;
import android.view.*;
import android.widget.*;
import static app.clipbridge.Ui.*;

/** Secondary controls, independent of the home workspace. */
public final class SettingsActivity extends Activity {
    private static final int CAMERA=1, QR=2, NOTIFY=3, FOLDER=4;
    private static Wire.Peer pendingPair;
    private static final String PHONE_NAME="phoneName";
    static String localName(Context c) {
        String model=Wire.safeName(Build.MANUFACTURER+" "+Build.MODEL,"Android 手机");
        return Wire.safeName(Preferences.store(c).getString(PHONE_NAME,null),model);
    }
    private Ui u;
    private LinearLayout page;
    static void open(Activity host,String raw) {
        pendingPair=null;
        if(raw!=null) try { pendingPair=Wire.Peer.parse(raw); }
        catch(IllegalArgumentException ignored) { Toast.makeText(host,"配对串无效",Toast.LENGTH_SHORT).show(); }
        host.startActivity(new Intent(host,SettingsActivity.class));
    }
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);u=new Ui(this);
        ScrollView screen=new ScrollView(this); screen.setFillViewport(true);screen.setVerticalScrollBarEnabled(false);
        FrameLayout center=new FrameLayout(this);
        page=u.col();page.setPadding(u.dp(22),u.dp(20),u.dp(22),u.dp(29));
        int width=Math.min(getResources().getDisplayMetrics().widthPixels,u.dp(610));
        center.addView(page,new FrameLayout.LayoutParams(width,-2,Gravity.TOP|Gravity.CENTER_HORIZONTAL));
        screen.addView(center);Ui.safeScreen(this,screen);
        Wire.Peer suggestion=pendingPair;pendingPair=null;
        if(suggestion!=null) page.post(()->confirmPair(suggestion));
    }
    private TextView filePin,deviceStatus;
    private final Runnable fileRefresh=this::refreshPin;
    private void refreshPin() {
        if(deviceStatus!=null) {
            SyncService active=SyncService.instance;
            deviceStatus.setText(active==null?"连接已暂停":active.online()?"已连接 · "+active.remoteName():
                active.deviceCode.isEmpty()?"等待 Windows 选择此手机":"设备核对码  "+active.deviceCode+"\n一致后请在电脑确认");
        }
        if(filePin==null) return;
        SyncService s=SyncService.instance;
        String pin=s==null?"":FileIdentity.display(Wire.filePhonePin(s.session()));
        filePin.setText(pin.isEmpty()?"需要双方使用新版；旧版或未验证连接仍需手动确认。":"本机文件指纹  "+pin);
        filePin.setTextColor(pin.isEmpty()?SOFT:ACCENT);
    }
    private void fileRuleChanged() {
        SyncService s=SyncService.instance;
        if(s!=null && s.files()!=null) s.files().revokeIfChanged();
        render();
    }
    @Override public void onResume() {super.onResume();SyncService.onChange=fileRefresh;render();}
    @Override public void onPause() {
        if(SyncService.onChange==fileRefresh) SyncService.onChange=null;
        super.onPause();
    }
    private void render() {
        page.removeAllViews();
        LinearLayout heading=u.row();
        TextView back=u.button("‹ 返回",false,this::finish);back.setMinHeight(u.dp(43));back.setPadding(u.dp(14),0,u.dp(14),0);
        heading.addView(back,new LinearLayout.LayoutParams(-2,-2));
        u.flex(heading,u.label("设置",26,WHITE,true),14);u.add(page,heading,0);

        final Wire.Mode mode=Vault.mode(this);
        LinearLayout network=section("连接方式","每条线路分别记住多台电脑，一次只连接一台。");
        LinearLayout choices=u.row();
        u.flex(choices,u.button("局域网",mode==Wire.Mode.LAN,()->switchMode(Wire.Mode.LAN)),0);
        u.flex(choices,u.button("组网穿透",mode==Wire.Mode.VPN,()->switchMode(Wire.Mode.VPN)),7);
        u.flex(choices,u.button("公网中继",mode==Wire.Mode.RELAY,()->switchMode(Wire.Mode.RELAY)),7);
        u.add(network,choices,11);
        if(mode==Wire.Mode.VPN) {
            u.add(network,u.label("依赖已有的私有 VPN 组网，不是公网中继。",13,ACCENT,true),10);
            u.add(network,u.button("查看组网连接步骤",false,this::vpnHelp),8);
        }
        u.add(network,u.button("本机名称 · "+localName(this),false,this::editName),8);
        u.add(page,network,21);

        Wire.Peer peer=Vault.load(this);
        SyncService running=SyncService.instance;
        String device=running==null || !running.online()?PeerChooser.title(this,peer):running.remoteName();
        String unpaired=mode==Wire.Mode.RELAY?"在 Windows 配置同一自建中继后，导入公网配对串。":
            mode==Wire.Mode.VPN?"先连接你已有的私有 VPN。在 Windows 选择「组网穿透」，填入手机的组网 IPv4，再用新配对码。":
            mode==Wire.Mode.LAN?"在 Windows 获取局域网二维码或配对串。":"请先选择连接方式。";
        LinearLayout pairing=section("设备配对 · "+Vault.label(mode),peer==null?unpaired:device+"\n指纹 "+peer.pin.substring(0,12));
        deviceStatus=u.label("",14,ACCENT,true);
        u.add(pairing,deviceStatus,10);
        if(mode!=null) {
            u.add(pairing,u.button("选择已保存的电脑",false,()->PeerChooser.show(this,()->{render();startSync();},this::addDesktop)),9);
            u.add(pairing,u.button("＋  添加电脑",peer==null,this::addDesktop),8);
        }
        if(peer!=null) {
            if(running==null)u.add(pairing,u.button("连接此设备",true,this::startSync),9);
            TextView forget=u.button("移除所选电脑",false,()->dialog("移除这台电脑？","停止连接，移除所选电脑在本线路的配对及自动收件授权。其他设备不会自动接替。","移除",()->{
                if(mode!=Vault.mode(this) || !Preferences.set(this,Preferences.RUN,false)){toast("未能暂停，未移除");return;}
                if(SyncService.instance!=null)SyncService.instance.stop();
                if(!Vault.clear(this,peer.pin))toast("移除失败，连接已暂停");
                render();
            }));
            forget.setTextColor(ROSE);u.add(pairing,forget,9);
        }
        u.add(page,pairing,13);

        LinearLayout sync=section("剪贴板","Windows 复制后自动接收。手机只在手动点「发送剪贴板」或确认分享时发出。");
        u.add(sync,toggle("仅接收电脑文本",SyncService.receiveOnly(this),v->{
            if(!SyncService.setReceiveOnly(this,v)) toast("设置未保存");
        }),9);
        boolean logging=Preferences.get(this,Preferences.PLAIN_HISTORY);
        u.add(sync,u.label("本机明文历史默认关闭。开启后最多保留最近 200 条；能读取本机文件的人可能看到内容。传输仍加密。",13,SOFT,false),11);
        if(logging)u.add(sync,u.button("查看明文历史",false,this::openHistory),10);
        u.add(sync,u.button(logging?"关闭并清空明文历史":"开启本机明文历史",false,this::toggleHistory),8);
        u.add(page,sync,13);

        Uri fileTree=FolderSaver.selected(this);
        boolean folder=fileTree!=null;
        boolean auto=AutoReceive.enabled(this,peer,fileTree);
        String hint=auto?"只自动保存当前线路所选电脑发来的文件；不覆盖、不自动打开。":
            !folder?"先选择本机默认目录，未开启时逐次确认。":
            !AutoReceive.local(fileTree)?"此目录需手动确认。自动接收请选择手机内部存储中的文件夹。":
            "关闭时逐次确认；开启后仅接收当前线路所选电脑的文件。";
        LinearLayout files=section("文件接收",hint);
        u.add(files,toggle("自动接收文件",auto,enabled->{
            if(enabled && peer==null) toast("请先配对当前线路的电脑");
            else if(enabled && !AutoReceive.local(fileTree)) {
                toast("请选择内部存储中的默认目录，再开启自动接收");
                pickFolder();
            } else if(!AutoReceive.set(this,peer,enabled)) toast("未能保存，自动接收未生效，请重试");
            fileRuleChanged();
        }),8);
        filePin=u.label("",13,ACCENT,true);
        refreshPin();
        u.add(files,filePin,6);
        u.add(files,u.label("双端 1.8 局域网无软件大小上限；组网穿透、公网中继仍为 2 GiB。接收大文件请留足存储空间。",13,SOFT,false),9);
        u.add(files,u.button(folder?"更换默认目录":"选择默认目录",false,this::pickFolder),12);
        if(folder) u.add(files,u.button("取消默认目录",false,()->{FolderSaver.clear(this);fileRuleChanged();}),8);
        u.add(page,files,13);

        LinearLayout phone=section("后台运行","允许通知并保持同步开启才能尝试开机恢复。暂停或系统强制停止后，不会被剪桥绕过。");
        u.add(phone,toggle("开机后尝试启动同步",Preferences.get(this,Preferences.BOOT),v->{
            if(!Preferences.set(this,Preferences.BOOT,v)) toast("设置未保存");
        }),9);
        u.add(phone,u.label(Preferences.exempt(this)?"电池优化：系统已豁免":"电池优化：未豁免",13,ACCENT,true),10);
        u.add(phone,u.button("系统电池优化设置",false,()->launch(new Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))),10);
        u.add(phone,u.button("本机后台权限说明",false,this::backgroundHelp),8);
        u.add(page,phone,13);

        String version="";
        try { version=" "+getPackageManager().getPackageInfo(getPackageName(),0).versionName; }
        catch(Exception ignored) {}
        LinearLayout help=section("关于剪桥"+version,"在此检查新版本，或选择更新下载线路。");
        u.add(help,u.button("检查更新",true,()->UpdateActivity.openFromSettings(this)),10);
        u.add(help,u.button("更新来源",false,()->UpdateActivity.openSourceSettings(this)),8);
        u.add(page,help,13);
    }
    private LinearLayout section(String title,String desc){
        LinearLayout v=u.card();v.addView(u.label(title,17,WHITE,true));u.add(v,u.label(desc,13,SOFT,false),9);return v;
    }
    private Switch toggle(String title,boolean value,java.util.function.Consumer<Boolean> use){
        Switch s=new Switch(this);s.setText(title);s.setTextColor(WHITE);s.setTextSize(15);s.setMinHeight(u.dp(47));
        s.setChecked(value);s.setOnCheckedChangeListener((v,b)->use.accept(b));return s;
    }
    private void openHistory() {
        startActivity(new Intent(this,HistoryActivity.class));
    }
    private void editName() {
        EditText field=new EditText(this);field.setSingleLine();field.setText(localName(this));
        field.setFilters(new android.text.InputFilter[]{new android.text.InputFilter.LengthFilter(96)});
        LinearLayout wrap=u.col();wrap.setPadding(u.dp(21),0,u.dp(21),0);wrap.addView(field);
        new AlertDialog.Builder(this).setTitle("本机显示名称").setMessage("此名称仅在下次连接时发给已配对的电脑。")
            .setView(wrap).setPositiveButton("保存",(d,w)->{
                String value=Wire.safeName(field.getText().toString(),"");
                if(!Preferences.store(this).edit().putString(PHONE_NAME,value).commit())toast("名称未保存");render();
            }).setNegativeButton("取消",null).show();
    }
    private void switchMode(Wire.Mode mode) {
        if(Vault.mode(this)==mode)return;
        String description=mode==Wire.Mode.VPN?"组网穿透依赖你已有的私有 VPN，不配置或启动 VPN，也不走公网中继。":
            mode==Wire.Mode.RELAY?"公网只连接你导入的自建中继。":"局域网只使用独立的局域网配对。";
        dialog("切换到"+Vault.label(mode)+"？","将停止当前连接，保留所有已保存的配对。切换后请手动连接。"+description,"切换",()->{
            if(!Preferences.set(this,Preferences.RUN,false)){toast("未能暂停自动启动，连接方式未更改");return;}
            if(SyncService.instance!=null)SyncService.instance.stop();
            if(!Vault.setMode(this,mode))toast("保存连接方式失败");
            render();
        });
    }
    private void vpnHelp() {
        new AlertDialog.Builder(this).setTitle("连接组网穿透")
            .setMessage("1. 让两端加入你已在使用的 Tailscale、ZeroTier 或 WireGuard 私有组网。剪桥不会安装、启动或配置 VPN。\n\n"+
                "2. 在手机的组网工具查看本机组网 IPv4。若工具按应用分流，允许剪桥走这个组网。\n\n"+
                "3. 在 Windows 剪桥选择实际的组网网卡并填入手机组网 IPv4，然后从手机扫码或粘贴新的组网配对串。无需公网端口映射。")
            .setPositiveButton("知道了",null).show();
    }
    private void addDesktop() {
        new AlertDialog.Builder(this).setTitle("添加电脑")
            .setItems(new String[]{"扫描配对码","粘贴配对串"},(d,w)->{if(w==0)scan();else pastePair();})
            .setNegativeButton("取消",null).show();
    }
    private void scan() {
        if(checkSelfPermission(Manifest.permission.CAMERA)!=PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.CAMERA},CAMERA);return;
        }
        startActivityForResult(new Intent(this,ScanActivity.class),QR);
    }
    private void pastePair() {
        try {
            ClipData clip=getSystemService(ClipboardManager.class).getPrimaryClip();
            if(clip!=null && clip.getItemCount()==1 && clip.getItemAt(0).getText()!=null) {
                String raw=clip.getItemAt(0).getText().toString();
                if(raw.trim().startsWith("clipbridge://")) { parsePair(raw);return; }
            }
        } catch(RuntimeException ignored){}
        EditText input=new EditText(this); input.setSingleLine();input.setHint("clipbridge://…");input.setTextSize(14);
        input.setInputType(InputType.TYPE_CLASS_TEXT|InputType.TYPE_TEXT_VARIATION_PASSWORD);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);input.setSaveEnabled(false);
        LinearLayout panel=u.col();panel.setPadding(u.dp(22),u.dp(7),u.dp(22),0);panel.addView(input);
        new AlertDialog.Builder(this).setTitle("粘贴完整配对串").setView(panel).setPositiveButton("核对",(d,w)->parsePair(input.getText().toString())).setNegativeButton("取消",null).show();
    }
    private void parsePair(String raw) {
        try {confirmPair(Wire.Peer.parse(raw));}
        catch(IllegalArgumentException e){toast("配对串无效，请重新扫码");}
    }
    private void confirmPair(Wire.Peer candidate) {
        if(candidate.mode()!=Vault.mode(this)) {
            toast("这是「"+Vault.label(candidate.mode())+"」配对串，请先在设置手动切换");return;
        }
        final boolean exists;
        try {exists=Vault.entry(this,candidate.pin)!=null;}
        catch(Exception e){toast("设备列表读取失败，已保留原配对");return;}
        String channel=candidate.relay()?"公网中继："+candidate.address:Vault.label(candidate.mode());
        dialog(exists?"连接已保存的电脑？":"添加并连接电脑？","Windows 电脑  ·  "+channel+"\n指纹前 12 位  "+candidate.pin.substring(0,12)+
            "\n\n与电脑显示的信息一致才能连接。Windows 新复制的文本可覆盖手机剪贴板；手机文本仅手动发送。","确认并开启",()->{
                if(candidate.mode()!=Vault.mode(this))return;
                PeerChooser.switchTo(this,()->{
                    try {Vault.save(this,candidate);render();startSync();}
                    catch(Exception e){toast("无法保存配对；请检查系统密钥库或本线路 16 台设备上限");render();}
                });
            });
    }
    private void startSync(){
        if(Vault.load(this)==null){toast("请先为当前连接方式配对");return;}
        if(Build.VERSION.SDK_INT>=33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)!=PackageManager.PERMISSION_GRANTED){
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS},NOTIFY);return;
        }
        if(!SyncService.notificationsOK(this)){toast("请开启通知后，返回首页继续同步");return;}
        if(!Preferences.set(this,Preferences.RUN,true)){toast("无法保存开启状态");return;}
        try{SyncService.startSelected(this);}
        catch(RuntimeException e){Preferences.set(this,Preferences.RUN,false);toast("无法启动同步，请在首页重试");}
    }
    private void pickFolder(){
        Intent i=new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION|
            Intent.FLAG_GRANT_WRITE_URI_PERMISSION|Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION|Intent.FLAG_GRANT_PREFIX_URI_PERMISSION)
            .putExtra(Intent.EXTRA_LOCAL_ONLY,true);
        try{startActivityForResult(i,FOLDER);}catch(Exception e){toast("系统目录选择器不可用");}
    }
    @Override protected void onActivityResult(int code,int result,Intent data){
        super.onActivityResult(code,result,data);
        if(result!=RESULT_OK||data==null)return;
        if(code==QR)parsePair(data.getStringExtra("uri"));
        else if(code==FOLDER){toast(FolderSaver.remember(this,data.getData(),data.getFlags())?"已设置默认目录":"该目录未授予长期读写权限");fileRuleChanged();}
    }
    @Override public void onRequestPermissionsResult(int code,String[] p,int[] g){
        super.onRequestPermissionsResult(code,p,g);boolean ok=g.length>0&&g[0]==PackageManager.PERMISSION_GRANTED;
        if(code==CAMERA){if(ok)scan();else toast("未授权相机，仍可粘贴配对串");}
        else if(code==NOTIFY){if(ok)startSync();else toast("已配对；允许通知后可在首页继续同步");}
    }
    private void toggleHistory(){
        if(Preferences.get(this,Preferences.PLAIN_HISTORY)) {
            dialog("关闭并清空明文历史？","只删除本机明文历史，不影响传输和 Windows 记录。","关闭并清空",()->{
                if(!Preferences.set(this,Preferences.PLAIN_HISTORY,false)){toast("设置未保存");return;}
                HistoryStore.get(this).plainErase(ok->runOnUiThread(()->{if(!isFinishing())toast(ok?"明文历史已清空":"明文历史清理失败，请重试");}));
                render();
            });
        } else dialog("允许明文保存在这台手机上？","接下来最多 200 条符合条件的同步文本将不加密写入应用目录。能读取本机数据的人可能看到。传输仍加密。如之前关闭时明文未清理完，会先清空残留明文。","同意并开启",()->{
            HistoryStore.get(this).plainErase(ok->runOnUiThread(()->{
                if(isFinishing()||isDestroyed())return;
                if(!ok || !Preferences.set(this,Preferences.PLAIN_HISTORY,true))toast("未开启，请重试");
                render();
            }));
        });
    }
    private void backgroundHelp() {
        String model=Build.MANUFACTURER+" "+Build.MODEL,maker=Build.MANUFACTURER.toLowerCase(java.util.Locale.ROOT);
        String labels="电池、后台运行和通知";
        if(maker.contains("xiaomi")||maker.contains("redmi")||maker.contains("poco"))labels="后台自启动或省电策略";
        else if(maker.contains("huawei")||maker.contains("honor"))labels="应用启动管理";
        else if(maker.contains("samsung"))labels="后台使用限制";
        else if(maker.contains("vivo")||maker.contains("oppo")||maker.contains("oneplus")||maker.contains("realme"))labels="自启动、后台耗电管理或应用电池用量";
        dialog("后台权限 · "+model,"可在系统设置中搜索「"+labels+"」；菜单因系统版本而异。系统权限由你决定，省电、锁屏或内存不足时仍可能限制后台。","打开应用设置",
            ()->launch(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.fromParts("package",getPackageName(),null))));
    }
    private void launch(Intent i){try{startActivity(i);}catch(Exception e){toast("请在系统设置中操作");}}
    private void dialog(String title,String body,String action,Runnable yes){
        new AlertDialog.Builder(this).setTitle(title).setMessage(body).setPositiveButton(action,(d,w)->yes.run()).setNegativeButton("取消",null).show();
    }
    private void toast(String s){Toast.makeText(this,s,Toast.LENGTH_SHORT).show();}
}
