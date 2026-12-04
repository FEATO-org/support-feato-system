"""Write a standalone reliability diagram from the P3.1 aggregate."""
from pathlib import Path
import json
import math
import xml.etree.ElementTree as ET

folder=Path("docs/racing/validation")
data=json.loads((folder/"p031-results.json").read_text())
colors={"A0":"#596578","A9":"#1565ae","B-field":"#19845e","BC-class-field":"#a94720"}
labels={"A0":"A0 現行","A9":"A9 温度7","B-field":"B-field 脚質","BC-class-field":"BC-class-field"}
svg=ET.Element("svg",{"xmlns":"http://www.w3.org/2000/svg","viewBox":"0 0 940 466",
                     "role":"img","aria-labelledby":"title desc"})
def add(tag,**attrs):
    return ET.SubElement(svg,tag,{k.replace("_","-"):str(v) for k,v in attrs.items()})
add("title",id="title").text="SFS P3.1 予測勝率の較正曲線"
add("desc",id="desc").text="開発と独立で、5ポイント刻みの平均予測勝率と実勝率を比較。対角線は一致、点の大きさは延べ出走数。"
add("style").text="text {font-family: -apple-system, sans-serif; fill: #172435;} .axis {font-size: 12px;} .title {font-size: 18px; font-weight: bold;}"
add("rect",width=940,height=466,fill="white")
def label(x,y,s,klass="axis",anchor="start"):
    add("text",x=x,y=y,text_anchor=anchor,**{"class":klass}).text=s
label(26,28,"SFS P3.1　予測勝率の較正曲線","title")
for panel,cohort,header in [(0,"Development","開発 15マスター"),(1,"Holdout","独立 8マスター")]:
    x0,y0,size=70+panel*440,379,296
    xy=lambda a,b:(x0+a*size,y0-b*size)
    label(x0,66,header,"title")
    for j in range(6):
        x,y=xy(j/5,j/5)
        add("path",d=f"M {x},{y0} V {y0-size} M {x0},{y} H {x0+size}",stroke="#dde4eb")
        label(x,y0+20,str(j*20),anchor="middle")
        label(x0-8,y+4,str(j*20),anchor="end")
    add("path",d=f"M {x0},{y0} H {x0+size} M {x0},{y0} V {y0-size}",stroke="#172435",fill="none")
    add("path",d=f"M {x0},{y0} L {x0+size},{y0-size}",stroke="#8c96a1",stroke_dasharray="5 4")
    label(x0+size/2,y0+42,"平均予測勝率 (%)",anchor="middle")
    label(x0-36,y0-size-2,"実勝率 (%)")
    for name,col in colors.items():
        bins=data[cohort]["Models"][name]["Bins"]
        pts=[]
        for i in range(20):
            b=bins.get(f"prob/{i}")
            if not b:continue
            n=b["Starts"]
            a,bval=b["Forecast"]/n,b["Wins"]/n
            pts.append((*xy(a,bval),n,a,bval))
        add("polyline",points=" ".join(f"{x:.2f},{y:.2f}" for x,y,_,_,_ in pts),
            fill="none",stroke=col,stroke_width=1.6)
        for x,y,n,a,bval in pts:
            node=add("circle",cx=f"{x:.2f}",cy=f"{y:.2f}",r=f"{min(4,1.1+math.log10(max(1,n))/1.7):.2f}",
                     fill=col,stroke="white",stroke_width=0.4)
            ET.SubElement(node,"title").text=f"{labels[name]}　{a:.2%} → {bval:.2%}　{n:,}出走"
for i,(name,col) in enumerate(colors.items()):
    x=73+200*i
    add("line",x1=x,x2=x+22,y1=446,y2=446,stroke=col,stroke_width=2)
    label(x+27,450,labels[name])
ET.ElementTree(svg).write(folder/"p031-calibration.svg",encoding="utf-8",xml_declaration=True)
