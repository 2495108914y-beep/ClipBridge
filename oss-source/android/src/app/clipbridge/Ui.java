package app.clipbridge;

import android.app.Activity;
import android.content.Context;
import android.graphics.Typeface;
import android.graphics.drawable.*;
import android.content.res.ColorStateList;
import android.view.*;
import android.widget.*;

final class Ui {
    static final int BG=0xFF0B1320, CARD=0xFF121F30, EDGE=0xFF24354B,
        ACCENT=0xFF79EAD2, WHITE=0xFFF1F6FC, SOFT=0xFFA8BACD, ROSE=0xFFFF9B9A;
    private final Context c;
    Ui(Context context) { c=context; }
    int dp(int value) { return (int)(c.getResources().getDisplayMetrics().density*value+0.5f); }
    GradientDrawable box(int color,int radius) {
        GradientDrawable g=new GradientDrawable();
        g.setShape(GradientDrawable.RECTANGLE); g.setCornerRadius(dp(radius)); g.setColor(color); return g;
    }
    GradientDrawable panel(int radius) {
        GradientDrawable fill=box(CARD,radius);
        fill.setStroke(dp(1),0xFF203145);
        return fill;
    }
    TextView label(String s,int size,int color,boolean bold) {
        TextView t=new TextView(c);
        t.setText(s); t.setTextSize(size); t.setTextColor(color);
        if(bold) t.setTypeface(Typeface.create("sans-serif-medium",Typeface.NORMAL));
        t.setLineSpacing(dp(2),1.04f);
        t.setIncludeFontPadding(false);
        return t;
    }
    TextView button(String s,boolean primary,Runnable r) {
        TextView b=label(s,15,primary?BG:WHITE,true);
        b.setGravity(Gravity.CENTER); b.setMinHeight(dp(50));
        b.setPadding(dp(7),dp(10),dp(7),dp(10));
        b.setBackground(new RippleDrawable(ColorStateList.valueOf(0x3356E6CA),box(primary?ACCENT:EDGE,15),null));
        b.setClickable(true); b.setFocusable(true); b.setOnClickListener(v->r.run());
        return b;
    }
    LinearLayout col() { LinearLayout v=new LinearLayout(c); v.setOrientation(LinearLayout.VERTICAL); return v; }
    LinearLayout row() { LinearLayout v=new LinearLayout(c); v.setGravity(Gravity.CENTER_VERTICAL); return v; }
    LinearLayout card() {
        LinearLayout v=col();
        v.setBackground(panel(23)); v.setPadding(dp(20),dp(20),dp(20),dp(20)); return v;
    }
    void add(LinearLayout parent,View v,int top) {
        LinearLayout.LayoutParams p=new LinearLayout.LayoutParams(-1,-2); p.topMargin=dp(top); parent.addView(v,p);
    }
    void flex(LinearLayout parent,View v,int left) {
        LinearLayout.LayoutParams p=new LinearLayout.LayoutParams(0,-2,1f); p.leftMargin=dp(left); parent.addView(v,p);
    }
    static void safeScreen(Activity a,View root) {
        a.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        root.setOnApplyWindowInsetsListener((v,i)->{
            v.setPadding(i.getSystemWindowInsetLeft(),i.getSystemWindowInsetTop(),
                         i.getSystemWindowInsetRight(),i.getSystemWindowInsetBottom()); return i;
        });
        a.setContentView(root);
    }
}
