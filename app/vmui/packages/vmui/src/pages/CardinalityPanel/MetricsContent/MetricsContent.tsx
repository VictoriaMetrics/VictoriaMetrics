import { FC } from "react";
import EnhancedTable from "../Table/Table";
import TableCells from "../Table/TableCells/TableCells";
import { Data, HeadCell } from "../Table/types";
import { MutableRef } from "preact/hooks";
import Tabs from "../../../components/Main/Tabs/Tabs";
import { useMemo, useState } from "preact/compat";
import { ArrowDownIcon, ChartIcon, InfoIcon, InfoOutlinedIcon, TableIcon } from "../../../components/Main/Icons";
import "./style.scss";
import classNames from "classnames";
import useDeviceDetect from "../../../hooks/useDeviceDetect";
import Tooltip from "../../../components/Main/Tooltip/Tooltip";
import SimpleBarChart from "../../../components/Chart/SimpleBarChart/SimpleBarChart";
import SafeHtml from "../../../components/Main/SafeHtml/SafeHtml";
import Button from "../../../components/Main/Button/Button";

interface MetricsProperties {
  rows: Data[];
  onActionClick: (name: string) => void;
  tabs: string[];
  chartContainer: MutableRef<HTMLDivElement> | undefined;
  totalSeries: number,
  totalSeriesPrev: number,
  sectionTitle: string;
  tip?: string;
  tableHeaderCells: HeadCell[];
  isPrometheus: boolean;
  isCollapsed: boolean;
  onToggleCollapse: () => void;
}

const MetricsContent: FC<MetricsProperties> = ({
  rows,
  tabs: tabsProps = [],
  chartContainer,
  totalSeries,
  totalSeriesPrev,
  onActionClick,
  sectionTitle,
  tip,
  tableHeaderCells,
  isPrometheus,
  isCollapsed,
  onToggleCollapse,
}) => {
  const { isMobile } = useDeviceDetect();
  const [activeTab, setActiveTab] = useState("table");

  const noDataPrometheus = isPrometheus && !rows.length;

  const tableCells = (row: Data) => (
    <TableCells
      row={row}
      tableHeaderCells={tableHeaderCells}
      totalSeries={totalSeries}
      totalSeriesPrev={totalSeriesPrev}
      onActionClick={onActionClick}
    />
  );

  const tabs = useMemo(() => tabsProps.map((t, i) => ({
    value: t,
    label: t,
    icon: i === 0 ? <TableIcon /> : <ChartIcon />
  })), [tabsProps]);

  return (
    <div
      className={classNames({
        "vm-metrics-content": true,
        "vm-metrics-content_mobile": isMobile,
        "vm-block": true,
        "vm-block_mobile": isMobile,
        "vm-metrics-content_collapsed": isCollapsed,
      })}
    >
      <div className="vm-metrics-content-header vm-section-header">
        <h5
          className={classNames({
            "vm-metrics-content-header__title": true,
            "vm-section-header__title": true,
            "vm-section-header__title_mobile": isMobile,
          })}
        >
          <Button
            className={classNames({
              "vm-metrics-content-header__collapse": true,
              "vm-metrics-content-header__collapse_collapsed": isCollapsed,
            })}
            variant="text"
            color="gray"
            size="small"
            startIcon={<ArrowDownIcon/>}
            ariaLabel={isCollapsed ? "Expand section" : "Collapse section"}
            onClick={onToggleCollapse}
          />
          {!isMobile && tip && (
            <Tooltip
              title={(
                <SafeHtml
                  tagName="p"
                  value={tip}
                  className="vm-metrics-content-header__tip"
                />
              )}
            >
              <div className="vm-metrics-content-header__tip-icon">
                <InfoOutlinedIcon/>
              </div>
            </Tooltip>
          )}
          {sectionTitle}
        </h5>
        {!isCollapsed && (
          <div className="vm-section-header__tabs">
            <Tabs
              activeItem={activeTab}
              items={tabs}
              onChange={setActiveTab}
            />
          </div>
        )}
      </div>
      {!isCollapsed && noDataPrometheus && (
        <div className="vm-metrics-content-prom-data">
          <div className="vm-metrics-content-prom-data__icon"><InfoIcon/></div>
          <h3 className="vm-metrics-content-prom-data__title">
            Prometheus Data Limitation
          </h3>
          <p className="vm-metrics-content-prom-data__text">
            Due to missing data from your Prometheus source, some tables may appear empty.<br/>
            This does not indicate an issue with your system or our tool.
          </p>
        </div>
      )}
      {!isCollapsed && !noDataPrometheus && activeTab === "table" && (
        <div
          ref={chartContainer}
          className={classNames({
            "vm-metrics-content__table": true,
            "vm-metrics-content__table_mobile": isMobile
          })}
        >
          <EnhancedTable
            rows={rows}
            headerCells={tableHeaderCells}
            defaultSortColumn={"value"}
            tableCells={tableCells}
          />
        </div>
      )}
      {!isCollapsed && !noDataPrometheus && activeTab === "graph" && (
        <div className="vm-metrics-content__chart">
          <SimpleBarChart data={rows.map(({ name, value }) => ({ name, value }))}/>
        </div>
      )}
    </div>
  );
};

export default MetricsContent;
